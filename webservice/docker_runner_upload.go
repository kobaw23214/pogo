package webservice

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"path"
	"strings"
	"time"
)

const backupTransfer = time.Hour

// ReceiveDataBackup makes a backup of what is sent.
func (r *DockerRunner) ReceiveDataBackup(ctx context.Context, rec Record, id string, content io.Reader) (DataBackup, error) {
	if err := r.checkBackup(rec, id); err != nil {
		return DataBackup{}, err
	}
	// Not with the data's lock: sending may take long, and the service goes on.
	ctx, end, err := r.beginBackup(ctx, rec, id, true)
	if err != nil {
		return DataBackup{}, err
	}
	defer end()
	ctx, cancel := context.WithTimeout(ctx, backupTransfer)
	defer cancel()
	// Who calls it off does not wait for the sender.
	if sender, ok := content.(interface{ Interrupt() }); ok {
		defer context.AfterFunc(ctx, sender.Interrupt)()
	}
	unlock, err := r.lockData(ctx, r.backupVolume(rec, id))
	if err != nil {
		return DataBackup{}, err
	}
	defer unlock()
	backup, err := r.makeBackup(ctx, rec, id, func(volume string) (summary treeSummary, at time.Time, err error) {
		labels := r.labels(rec, false)
		var space struct{ Free int64 }
		if err := r.helper(ctx, r.dataHelper(labels, volume+"-help", "space", map[string]any{"path": resultDir}, nil, backupFinish, volumeMount(volume, resultDir, true)), &space, nil); err != nil {
			return summary, at, err
		}
		if err := r.receiveData(ctx, labels, volume, content, space.Free-dataReserve); err != nil {
			return summary, at, err
		}
		h := r.dataHelper(labels, volume+"-help", "backup", map[string]any{"result": resultDir}, nil, backupFinish, volumeMount(volume, resultDir, false))
		if err := r.createHelper(ctx, h); err != nil {
			return summary, at, err
		}
		defer r.dropHelper(h.name)
		if err := r.startHelper(ctx, h.name); err != nil {
			return summary, at, err
		}
		if err := r.waitExit(ctx, h.name); err != nil {
			return summary, at, err
		}
		return summary, time.Now(), r.lastLine(ctx, h.name, &summary)
	})
	var typed *Error
	if err != nil && !errors.As(err, &typed) {
		log.Printf("web backup %s could not be received: %v", r.backupVolume(rec, id), err)
		err = runnerUnavailable("the backup could not be stored")
	}
	return backup, err
}

// receiveData puts what is sent into the volume of a backup.
func (r *DockerRunner) receiveData(ctx context.Context, labels map[string]string, volume string, content io.Reader, free int64) error {
	loader := r.dataHelper(labels, volume+"-load", "space", nil, nil, 0, volumeMount(volume, resultDir, false))
	loader.memoryMiB = 64
	if err := r.createHelper(ctx, loader); err != nil {
		return err
	}
	defer r.dropHelper(loader.name)
	reading, writing := io.Pipe()
	cleaned := make(chan error, 1)
	go func() {
		err := cleanData(content, writing, dataLimits{bytes: r.opts.DataBytesLimit, free: free, files: maxDataFiles, names: maxDataNames})
		_ = writing.CloseWithError(err)
		cleaned <- err
	}()
	res, err := r.long(ctx, "PUT", "/containers/"+loader.name+"/archive?copyUIDGID=false&path="+url.QueryEscape(resultDir), reading, "application/x-tar")
	if err == nil {
		res.Body.Close()
	}
	_ = reading.CloseWithError(io.ErrClosedPipe)
	cleanErr := <-cleaned
	var typed *Error
	if errors.As(cleanErr, &typed) {
		return cleanErr // it is why Docker had no more to read
	}
	return errors.Join(err, cleanErr)
}

type dataLimits struct {
	bytes int64 // that a service may have
	free  int64 // that the disk has
	files int   // and directories
	names int   // and what else is known of each
}

func badBackup(name, what string) error {
	return &Error{Code: CodeBackupInvalid, Message: fmt.Sprintf("backup entry %q %s", shorten(name), what), Details: map[string]any{"path": shorten(name)}}
}

// cleanData reads an archive of data that somebody sends, and writes one for the
// volume of a backup as it goes. Anything but files and directories refuses it.
func cleanData(in io.Reader, out io.Writer, limits dataLimits) error {
	source := &watchedReader{r: in}
	counted := &countedReader{r: source}
	reader, writer := tar.NewReader(counted), tar.NewWriter(out)
	const isFile, isDir = 1, 2
	seen := map[string]byte{"": isDir}
	entries, names, used := 0, 0, int64(dataBlock) // of the directory itself
	take := func(name string, bytes int64) error {
		if entries++; entries > limits.files {
			return badBackup(name, fmt.Sprintf("is one too many: there may be %d files and directories", limits.files))
		}
		if names += len(name) + 100; names > limits.names {
			return badBackup(name, "is one too many: all names together are too long")
		}
		if used += (bytes + dataBlock - 1) / dataBlock * dataBlock; used > limits.bytes {
			return badBackup(name, fmt.Sprintf("makes it larger than the %d MiB of data that the service may have", limits.bytes>>20))
		}
		if used > limits.free {
			return &Error{Code: "STORAGE_LIMIT_EXCEEDED", Message: fmt.Sprintf("the backup would leave less than %d MiB of the disk of this machine", dataReserve>>20), Details: map[string]any{"limit": "disk"}}
		}
		return nil
	}
	var directory func(name string) error
	directory = func(name string) error {
		switch seen[name] {
		case isDir:
			return nil
		case isFile:
			return badBackup(name, "is both a file and a directory")
		}
		if parent, _ := path.Split(name); parent != "" {
			if err := directory(strings.TrimSuffix(parent, "/")); err != nil {
				return err
			}
		}
		if err := take(name, dataBlock); err != nil {
			return err
		}
		seen[name] = isDir
		return writer.WriteHeader(&tar.Header{Name: treeFiles + "/" + name + "/", Typeflag: tar.TypeDir, Mode: 0755})
	}
	if err := writer.WriteHeader(&tar.Header{Name: treeFiles + "/", Typeflag: tar.TypeDir, Mode: 0755}); err != nil {
		return err
	}
	for {
		before := counted.n
		h, err := reader.Next()
		if err == io.EOF {
			// The end of an archive is two blocks of zeros, after what pads its last
			// entry. One that is cut where an entry ends has not all of them.
			if counted.n-before < 1024 {
				return Fail(CodeBackupInvalid, "the archive ends before its end")
			}
			break
		}
		if err != nil {
			return backupBroken(source, err)
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		name, err := dataPath(h.Name)
		if err != nil {
			return err
		}
		switch {
		case h.Typeflag == tar.TypeDir:
			if err := directory(name); err != nil {
				return err
			}
			continue
		case h.Typeflag != tar.TypeReg:
			return badBackup(h.Name, "is neither a file nor a directory")
		case name == "" || seen[name] == isDir:
			return badBackup(h.Name, "is both a file and a directory")
		case seen[name] == isFile:
			return badBackup(h.Name, "is there twice")
		}
		if parent, _ := path.Split(name); parent != "" {
			if err := directory(strings.TrimSuffix(parent, "/")); err != nil {
				return err
			}
		}
		if err := take(name, max(h.Size, 1)); err != nil {
			return err
		}
		seen[name] = isFile
		clean := &tar.Header{Name: treeFiles + "/" + name, Typeflag: tar.TypeReg, Size: h.Size, Mode: 0644, ModTime: h.ModTime.Truncate(time.Second)}
		if h.Mode&0111 != 0 {
			clean.Mode = 0755
		}
		if err := writer.WriteHeader(clean); err != nil {
			return err
		}
		target := &watchedWriter{w: writer}
		if _, err := io.Copy(target, reader); err != nil {
			if target.err != nil {
				return target.err
			}
			return backupBroken(source, err)
		}
	}
	return writer.Close()
}

// countedReader counts what was read.
type countedReader struct {
	r io.Reader
	n int64
}

func (c *countedReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// backupBroken is what becomes of an archive that cannot be read on.
func backupBroken(source *watchedReader, err error) error {
	if source.err != nil {
		return &Error{Code: "RUNNER_UNAVAILABLE", Message: "the backup that was being sent broke off", Retryable: true}
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return Fail(CodeBackupInvalid, "the archive ends in the middle of an entry")
	}
	return Fail(CodeBackupInvalid, "the backup is not a tar archive")
}

// dataPath is the path of an entry below the data directory, which is "".
func dataPath(name string) (string, error) {
	if name == "" || len(name) > maxDataPath || strings.ContainsRune(name, 0) || path.IsAbs(name) {
		return "", badBackup(name, "is not a path in the data directory")
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == ".." || len(part) > maxSourceName {
			return "", badBackup(name, "is not a path in the data directory")
		}
	}
	clean := path.Clean(name)
	if clean == "." {
		return "", nil
	}
	if strings.HasPrefix(clean, stagePrefix) {
		return "", badBackup(name, "has a name that the platform keeps for itself")
	}
	return clean, nil
}
