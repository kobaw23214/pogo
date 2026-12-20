package webservice

import (
	"archive/tar"
	"encoding/json"
	"errors"
	"io"
	"path"
	"strings"
)

// A source that is started as it is, from a snapshot or from the result of a
// build without steps, must be all there is: nothing installs anything for it.

// privatePath refuses what is private, or was generated elsewhere.
func privatePath(name string) error {
	for _, part := range strings.Split(name, "/") {
		if part == ".git" || part == ".venv" || part == "node_modules" || part == ".env" || strings.HasPrefix(part, ".env.") {
			return Fail("INVALID_PROJECT_ROOT", "private or generated snapshot path")
		}
	}
	return nil
}

func needsInstaller(name string, size int64) error {
	if path.Base(name) == "requirements.txt" && size > 0 {
		return Fail("DEPENDENCY_UNSUPPORTED", "dependency installation requires the controlled installer profile")
	}
	return nil
}

// checkSnapshot applies a profile's own rules to a source archive.
func checkSnapshot(profile string, archive io.Reader) error {
	check := snapshotChecks[profile]
	if check == nil {
		return nil
	}
	reader := tar.NewReader(archive)
	for {
		h, err := reader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return Fail("INVALID_PROJECT_ROOT", "invalid project archive")
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		if err := check(h.Name, h.Size, reader); err != nil {
			return err
		}
	}
}

// checkPlainResult applies all of these rules to a result that was made without
// steps, as Docker archives the volume that holds it.
func checkPlainResult(profile string, archive io.Reader) error {
	reader, complete := tar.NewReader(archive), false
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		// out/manifest.json and out/files/…: the first is the volume's own name.
		_, name, _ := strings.Cut(path.Clean(h.Name), "/")
		if name == "manifest.json" {
			var manifest struct{ Directories []string }
			if err := json.NewDecoder(reader).Decode(&manifest); err != nil {
				return err
			}
			complete = true
			for _, dir := range manifest.Directories {
				if err := privatePath(dir); err != nil {
					return refusedAt(dir, err)
				}
			}
			continue
		}
		name, inside := strings.CutPrefix(name, "files/")
		if !inside || h.Typeflag == tar.TypeDir {
			continue
		}
		err = privatePath(name)
		if err == nil {
			err = needsInstaller(name, h.Size)
		}
		if check := snapshotChecks[profile]; err == nil && check != nil {
			err = check(name, h.Size, reader)
		}
		if err != nil {
			return refusedAt(name, err)
		}
	}
	if !complete {
		return errors.New("the result has no manifest")
	}
	return nil
}

// refusedAt says which file it was. There is no output of a step to say it in.
func refusedAt(name string, err error) error {
	var refused *Error
	if !errors.As(err, &refused) {
		return err
	}
	return &Error{Code: refused.Code, Message: shorten(name) + ": " + refused.Message, Details: map[string]any{"path": name}}
}
