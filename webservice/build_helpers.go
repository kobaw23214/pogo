package webservice

// The programs of a build's trusted helpers. They run in the runner's own
// image, without a network, and take their settings as JSON in their only
// argument. What they look at was made by untrusted code: they open nothing
// through a link, and wait for nothing. None of them runs while a step does,
// but for the one that measures.

// Limits that are not the host's to choose.
const (
	maxArtifactFiles = 100_000
	maxReportBytes   = 5 << 20
	maxReportFiles   = 2000
	maxReportName    = 512 // bytes
	maxTreeDepth     = 256
)

// pythonOwnVolumes gives the roots of a build's volumes to the user of its
// steps. The extraction of an archive leaves the root of its target as it is.
const pythonOwnVolumes = `
import json, os, sys
config = json.loads(sys.argv[1])
for path, mode in config['roots'].items():
    os.chmod(path, mode)
    os.chown(path, 1000, 1000)
`

const pythonTree = `
import errno, hashlib, json, os, stat, sys

class Refused(Exception):
    pass

def refuse(code, message, **details):
    raise Refused({'code': code, 'message': message, 'details': details})

def shown(names):
    text = '/'.join(names).encode('utf-8', 'replace').decode()
    return text if len(text) <= 200 else text[:200] + '...'

def parts(pattern):
    # '**' is any number of directories, also none; at the end it is anything
    # below, at least one name.
    found = [part for part in pattern.split('/') if part not in ('', '.')]
    if found and found[-1] == '**':
        found.append('*')
    return found

def wild(part):
    return '*' in part or '?' in part

def matches_name(part, name):
    # '*' is any characters, '?' is one.
    p = n = 0
    star, mark = -1, 0
    while n < len(name):
        if p < len(part) and part[p] == '*':
            star, mark = p, n
            p += 1
        elif p < len(part) and part[p] in ('?', name[n]):
            p, n = p + 1, n + 1
        elif star >= 0:
            mark += 1
            p, n = star + 1, mark
        else:
            return False
    return part[p:].strip('*') == ''

def matches(pattern, names):
    p = n = 0
    star, mark = -1, 0
    while n < len(names):
        if p < len(pattern) and pattern[p] == '**':
            star, mark = p, n
            p += 1
        elif p < len(pattern) and matches_name(pattern[p], names[n]):
            p, n = p + 1, n + 1
        elif star >= 0:
            mark += 1
            p, n = star + 1, mark
        else:
            return False
    return p == len(pattern)  # parts leaves none that ends with '**'

def leads_to(pattern, names):
    # Whether something below this directory can match.
    for part, name in zip(pattern, names):
        if part == '**':
            return True
        if not matches_name(part, name):
            return False
    return len(pattern) > len(names)

def open_directory(path, dir_fd=None):
    return os.open(path, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=dir_fd)

def unreadable(names):
    refuse('ARTIFACT_INVALID', 'cannot read ' + (shown(names) or 'the project directory'))

def walk(fd, names, visit, unreadable=unreadable):
    # visit answers whether a directory is entered.
    if len(names) > DEPTH:
        refuse('ARTIFACT_INVALID', 'directories are nested too deep at ' + shown(names))
    with os.scandir(fd) as entries:
        found = sorted((entry.name for entry in entries), key=os.fsencode)
    for name in found:
        below = names + [name]
        try:
            info = os.stat(name, dir_fd=fd, follow_symlinks=False)
        except PermissionError:
            unreadable(below)
            continue
        if visit(fd, below, info) and stat.S_ISDIR(info.st_mode):
            try:
                child = open_directory(name, fd)
            except PermissionError:
                unreadable(below)
                continue
            try:
                walk(child, below, visit, unreadable)
            finally:
                os.close(child)

def copy_file(source, dir_fd, target, room):
    # A regular file, as it is now: its content, time and whether it can be
    # executed. Returns None if it is something else by now.
    fd = os.open(source, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC, dir_fd=dir_fd)
    with os.fdopen(fd, 'rb', buffering=0) as reader:
        info = os.fstat(reader.fileno())
        if not stat.S_ISREG(info.st_mode):
            return None
        os.makedirs(os.path.dirname(target), exist_ok=True)
        size, content = 0, hashlib.sha256()
        with open(target, 'wb') as writer:
            while True:
                data = reader.read(1 << 20)
                if not data:
                    break
                size += len(data)
                if size > room:
                    raise OverflowError
                content.update(data)
                writer.write(data)
        executable = bool(info.st_mode & 0o111)
        os.chmod(target, 0o755 if executable else 0o644)
        os.utime(target, ns=(info.st_mtime_ns, info.st_mtime_ns))
        return executable, size, content.hexdigest()

def run(action):
    try:
        print(json.dumps(action(json.loads(sys.argv[1])), separators=(',', ':')))
    except Refused as refusal:
        print(json.dumps({'error': refusal.args[0]}))
        sys.exit(2)
    except OSError as error:
        if error.errno in (errno.ENOSPC, errno.EDQUOT):
            print(json.dumps({'error': {'code': 'BUILD_LIMIT_EXCEEDED', 'message': 'the disk of this machine is full', 'details': {'limit': 'disk'}}}))
            sys.exit(2)
        print(json.dumps({'exception': type(error).__name__, 'detail': str(error)[:300]}))
        sys.exit(3)
    except Exception as error:
        print(json.dumps({'exception': type(error).__name__, 'detail': str(error)[:300]}))
        sys.exit(3)
`

// pythonCollect copies what the manifest keeps of a build out of the source
// volume. The digest of a result is that of its manifest: the path, size and
// SHA-256 of every file and whether it can be executed.
const pythonCollect = pythonTree + `
def collect(config):
    global DEPTH
    DEPTH = config['max_depth']
    wanted, trees = [], []
    for text in config['include']:
        pattern = parts(text)
        wanted.append(pattern)
        # A name is a file, or a directory and all that is in it. A pattern is
        # only files, unless it ends with '**'.
        if not pattern or not wild(pattern[-1]):
            trees += [pattern, pattern + ['**', '*']]
        elif pattern[-2:] == ['**', '*']:
            trees.append(pattern)
    wanted += trees
    files, directories, left = [], [], []
    total = 0
    def visit(fd, names, info):
        nonlocal total
        if stat.S_ISDIR(info.st_mode):
            if any(matches(pattern, names) for pattern in trees):
                directories.append('/'.join(names))
            return any(leads_to(pattern, names) for pattern in wanted)
        if not any(matches(pattern, names) for pattern in wanted):
            return False
        if len(files) >= config['max_files']:
            refuse('ARTIFACT_INVALID', 'the build result has more than %d files' % config['max_files'])
        kept = None
        if stat.S_ISREG(info.st_mode):
            path = '/'.join(names)
            try:
                kept = copy_file(names[-1], fd, os.path.join(config['result'], 'files', path), config['max_bytes'] - total)
            except OverflowError:
                refuse('BUILD_LIMIT_EXCEEDED', 'the build result is larger than the disk the build may use', limit='disk')
            except PermissionError:
                unreadable(names)
        if kept is None:
            left.append(shown(names))
        else:
            files.append([path, *kept])
            total += kept[1]
        return False
    try:
        root = open_directory(config['source'])
    except PermissionError:
        unreadable([])
    try:
        walk(root, [], visit)
    finally:
        os.close(root)
    if not files:
        refuse('ARTIFACT_INVALID', 'no file matches include: ' + ', '.join(config['include'])[:500])
    entry = ''
    if config['entry']:
        pattern = parts(config['entry'])
        found = [file[0] for file in files if matches(pattern, file[0].split('/'))]
        if len(found) != 1:
            refuse('ARTIFACT_INVALID', 'entry %s matches %d of the files that are kept, and must match one%s' % (
                config['entry'], len(found), ': ' + ', '.join(shown([path]) for path in found[:5]) if found else ''), matches=len(found))
        entry = found[0]
        if entry != shown([entry]) or any(ord(letter) < 32 or ord(letter) == 127 for letter in entry):
            refuse('ARTIFACT_INVALID', 'the name of the entry file is too long or not plain text')
    files.sort(key=lambda file: os.fsencode(file[0]))
    manifest = json.dumps({'directories': sorted(directories, key=os.fsencode), 'files': files}, separators=(',', ':')).encode()
    with open(os.path.join(config['result'], 'manifest.json'), 'wb') as writer:
        writer.write(manifest)
    return {'digest': hashlib.sha256(manifest).hexdigest(), 'bytes': total, 'files': len(files), 'entry': entry, 'left': len(left), 'left_names': left[:5]}
run(collect)
`

// pythonReports copies the files that match a step's report, up to a size.
const pythonReports = pythonTree + `
def reports(config):
    global DEPTH
    DEPTH = config['max_depth']
    room, count, left = config['max_bytes'], 0, 0
    for step in config['steps']:
        pattern = parts(step['report'])
        base = os.path.join(config['result'], str(step['step']))
        def visit(fd, names, info):
            nonlocal room, count, left
            if stat.S_ISDIR(info.st_mode):
                return leads_to(pattern, names)
            if not stat.S_ISREG(info.st_mode) or not matches(pattern, names):
                return False
            path = '/'.join(names)
            try:
                if len(path.encode()) > config['max_name'] or count >= config['max_files'] or info.st_size > room:
                    raise OverflowError
                kept = copy_file(names[-1], fd, os.path.join(base, path), room)
            except (OverflowError, UnicodeEncodeError, PermissionError):
                left += 1
                return False
            if kept:
                room, count = room - kept[1], count + 1
            return False
        try:
            # One name at a time: none of them may be a link.
            fd = open_directory(config['source'])
            for name in parts(step['workdir']):
                fd, above = open_directory(name, fd), fd
                os.close(above)
        except OSError:
            continue
        try:
            walk(fd, [], visit, lambda names: None)
        except Refused:
            left += 1
        finally:
            os.close(fd)
    return {'files': count, 'left': left}
run(reports)
`

// pythonLaunch copies a build result into a generation's work volume, and
// proves on the way that it is the one that was asked for.
const pythonLaunch = pythonTree + `
def launch(config):
    with open(os.path.join(config['result'], 'manifest.json'), 'rb') as reader:
        data = reader.read()
    if hashlib.sha256(data).hexdigest() != config['digest']:
        refuse('ARTIFACT_INVALID', 'the stored build result is not the one that was asked for')
    manifest = json.loads(data)
    if config['entry'] and all(file[0] != config['entry'] for file in manifest['files']):
        refuse('ARTIFACT_INVALID', 'the build result has no file ' + shown([config['entry']]))
    for path in manifest['directories']:
        os.makedirs(os.path.join(config['work'], path), exist_ok=True)
    for path, executable, size, digest in manifest['files']:
        try:
            kept = copy_file(os.path.join(config['result'], 'files', path), None, os.path.join(config['work'], path), size)
        except OverflowError:
            kept = None
        except OSError as error:
            if error.errno not in (errno.ENOENT, errno.ENOTDIR, errno.ELOOP, errno.EACCES):
                raise
            kept = None
        if kept != (executable, size, digest):
            refuse('ARTIFACT_INVALID', 'the stored build result was damaged: ' + shown([path]))
    return {'files': len(manifest['files'])}
run(launch)
`

// pythonWatch measures what a build's volumes hold, over and over. It runs as
// root with the one capability to look into every directory, so that a build
// cannot hide a directory from it by its mode. It opens no file.
const pythonWatch = `
import json, os, stat, sys, time
config = json.loads(sys.argv[1])
# The least that a file takes, also one with nothing in it: a file system has
# only so many of them.
LEAST = 4096
def measure(path):
    total, seen = 0, set()
    def visit(fd, depth):
        nonlocal total
        if depth > config['max_depth']:
            raise RecursionError('directories are nested too deep')
        try:
            entries = os.scandir(fd)
        except FileNotFoundError:
            return
        with entries:
            for entry in entries:
                try:
                    info = os.stat(entry.name, dir_fd=fd, follow_symlinks=False)
                    if stat.S_ISDIR(info.st_mode):
                        total += max(info.st_blocks * 512, LEAST)
                        child = os.open(entry.name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=fd)
                        try:
                            visit(child, depth + 1)
                        finally:
                            os.close(child)
                        continue
                except (FileNotFoundError, NotADirectoryError):
                    continue
                if info.st_nlink > 1:
                    if (info.st_dev, info.st_ino) in seen:
                        continue
                    seen.add((info.st_dev, info.st_ino))
                total += max(info.st_blocks * 512, LEAST)
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        visit(fd, 0)
    finally:
        os.close(fd)
    return total
reading = 0
while True:
    began = time.monotonic()
    reading += 1
    try:
        used = [measure(path) for path in config['paths']]
    except RecursionError:
        print(json.dumps({'deep': True}), flush=True)
        sys.exit(3)
    space = os.statvfs(config['paths'][0])
    free = space.f_bavail * space.f_frsize
    if space.f_files:
        free = min(free, space.f_favail * LEAST)
    print(json.dumps({'reading': reading, 'used': used, 'free': free}), flush=True)
    time.sleep(max(config['pause'], 3 * (time.monotonic() - began)))
`

// pythonData copies, stages and swaps the data of a service. It runs as root with
// the few capabilities that each of these takes, since the data is whatever the
// service made of it; no program of the service runs meanwhile.
const pythonData = pythonTree + `
import time

# Where data is staged is named like this; a backup has nothing of it, nor of the
# place for temporary files that the platform gives to a service.
STAGE = '.pogo-restore-'
TEMPORARY = '.tmp'

def invalid(message, names):
    refuse('BACKUP_INVALID', message + ': ' + shown(names), path=shown(names))

def full(reserve):
    refuse('STORAGE_LIMIT_EXCEEDED', 'this would leave less than %d MiB of the disk of this machine' % (reserve >> 20), limit='disk')

def free(path):
    space = os.statvfs(path)
    return space.f_bavail * space.f_frsize

def copy_tree(source, target, config, owner=None):
    # Copies a tree, or only reads it, and returns its manifest. Modes become what
    # they are in a result; links and special files are left out and counted.
    files, directories, skipped_names = [], [], []
    total = skipped = 0
    def room():
        most = config['max_bytes'] - total
        return most if target is None else min(most, free(target) - config['reserve'])
    def finish(fd):
        if owner:
            os.fchown(fd, *owner)
    def copy(name, source_fd, target_fd, names):
        nonlocal total
        fd = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC, dir_fd=source_fd)
        with os.fdopen(fd, 'rb', buffering=0) as reader:
            info = os.fstat(fd)
            size, content, most = 0, hashlib.sha256(), room()
            executable = bool(info.st_mode & 0o111)
            out = None if target_fd is None else os.open(name, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_CLOEXEC, 0o600, dir_fd=target_fd)
            try:
                while True:
                    data = reader.read(1 << 20)
                    if not data:
                        break
                    size += len(data)
                    if size > most:
                        if total + size > config['max_bytes']:
                            refuse('STORAGE_LIMIT_EXCEEDED', 'the data has more than the %d MiB that a service may have' % (config['max_bytes'] >> 20), limit='data', path=shown(names))
                        full(config['reserve'])
                    content.update(data)
                    while out is not None and data:
                        data = data[os.write(out, data):]
                if out is not None:
                    os.fchmod(out, 0o755 if executable else 0o644)
                    os.utime(out, ns=(info.st_mtime_ns, info.st_mtime_ns))
                    finish(out)
            finally:
                if out is not None:
                    os.close(out)
        total += size
        files.append(['/'.join(names), executable, size, content.hexdigest()])
    def enter(source_fd, target_fd, names):
        nonlocal skipped
        if len(names) > config['max_depth']:
            invalid('directories are nested too deep', names)
        with os.scandir(source_fd) as entries:
            found = sorted((entry.name for entry in entries), key=os.fsencode)
        for name in found:
            below = names + [name]
            if config.get('live') and not names and (name == TEMPORARY or name.startswith(STAGE)):
                continue
            info = os.stat(name, dir_fd=source_fd, follow_symlinks=False)
            if not stat.S_ISDIR(info.st_mode) and not stat.S_ISREG(info.st_mode):
                skipped += 1
                if len(skipped_names) < 5:
                    skipped_names.append(shown(below))
                continue
            if len(files) + len(directories) >= config['max_files']:
                invalid('there are more than %d files' % config['max_files'], below)
            if len(os.fsencode('/'.join(below))) > config['max_path']:
                invalid('a path is too long', below)
            if stat.S_ISREG(info.st_mode):
                copy(name, source_fd, target_fd, below)
                continue
            directories.append('/'.join(below))
            child, out = open_directory(name, source_fd), None
            try:
                if target_fd is not None:
                    os.mkdir(name, 0o755, dir_fd=target_fd)
                    out = open_directory(name, target_fd)
                enter(child, out, below)
                if out is not None:
                    os.fchmod(out, 0o755)
                    finish(out)
            finally:
                os.close(child)
                if out is not None:
                    os.close(out)
    roots = [open_directory(source), None if target is None else open_directory(target)]
    try:
        enter(*roots, [])
    finally:
        for fd in roots:
            if fd is not None:
                os.close(fd)
    files.sort(key=lambda file: os.fsencode(file[0]))
    manifest = json.dumps({'directories': sorted(directories, key=os.fsencode), 'files': files}, separators=(',', ':')).encode()
    return manifest, {'digest': hashlib.sha256(manifest).hexdigest(), 'bytes': total, 'files': len(files), 'skipped': skipped, 'skipped_names': skipped_names}

def settle(path, data):
    # A file that is there as a whole, or not.
    with open(path + '.new', 'wb') as writer:
        writer.write(data)
        writer.flush()
        os.fsync(writer.fileno())
    os.rename(path + '.new', path)
    fd = open_directory(os.path.dirname(path))
    try:
        os.fsync(fd)
    finally:
        os.close(fd)

def backup(config):
    # The manifest comes last, and makes the backup one.
    go = config.get('go')
    if go:
        # Not a moment later than the service is paused. Docker is still busy with
        # the file when it is there, so that it stays.
        deadline = time.monotonic() + config['patience']
        while not os.path.lexists(go):
            if time.monotonic() > deadline:
                refuse('RUNNER_UNAVAILABLE', 'the copy was never asked for')
            time.sleep(0.005)
    files = os.path.join(config['result'], 'files')
    if config.get('live'):
        os.mkdir(files, 0o755)
        manifest, summary = copy_tree(config['source'], files, config)
    else:
        os.makedirs(files, exist_ok=True)
        manifest, summary = copy_tree(files, None, config)
    print(json.dumps({'copied': True}), flush=True)
    if len(manifest) > config['max_manifest']:
        refuse('BACKUP_INVALID', 'there are too many files, with too long names')
    os.sync()
    settle(os.path.join(config['result'], 'manifest.json'), manifest)
    return summary

def remove(parent, name):
    # However deep it is: the directories in a directory come out of it first, to
    # beside it. Wherever this ends, all of it is below the name.
    try:
        base = open_directory(name, parent)
    except FileNotFoundError:
        return
    def is_directory(name, fd):
        return stat.S_ISDIR(os.stat(name, dir_fd=fd, follow_symlinks=False).st_mode)
    def names(fd):
        with os.scandir(fd) as entries:
            return [entry.name for entry in entries]
    count = 0
    try:
        while True:
            found = names(base)
            if not found:
                break
            for current in found:
                if not is_directory(current, base):
                    os.unlink(current, dir_fd=base)
                    continue
                fd = open_directory(current, base)
                try:
                    for below in names(fd):
                        if not is_directory(below, fd):
                            os.unlink(below, dir_fd=fd)
                            continue
                        while exists(base, '.out-%d' % count):
                            count += 1
                        os.rename(below, '.out-%d' % count, src_dir_fd=fd, dst_dir_fd=base)
                finally:
                    os.close(fd)
                os.rmdir(current, dir_fd=base)
    finally:
        os.close(base)
    os.rmdir(name, dir_fd=parent)

def exists(base, name):
    try:
        os.stat(name, dir_fd=base, follow_symlinks=False)
        return True
    except FileNotFoundError:
        return False

def manifest_of(config):
    try:
        with open(os.path.join(config['backup'], 'manifest.json'), 'rb') as reader:
            stored = reader.read()
    except FileNotFoundError:
        refuse('BACKUP_INVALID', 'the stored backup was damaged: manifest.json', path='manifest.json')
    if hashlib.sha256(stored).hexdigest() != config['digest']:
        refuse('BACKUP_INVALID', 'the stored backup is not the one that was asked for')
    return stored

def needed(stored):
    # As it will be measured: the directory itself, too.
    listed = json.loads(stored)
    return 4096 * (1 + len(listed['directories']) + sum(-(-file[2] // 4096) for file in listed['files']))

def need(config):
    return {'need': needed(manifest_of(config))}

def stage(config):
    # A copy of a backup, beside the data that it is to replace. That it is the
    # whole of the backup is proved by its manifest.
    stored = manifest_of(config)
    if not os.path.isdir(os.path.join(config['backup'], 'files')):
        refuse('BACKUP_INVALID', 'the stored backup was damaged: files', path='files')
    if needed(stored) > free(config['data']) - config['reserve']:
        full(config['reserve'])
    data = open_directory(config['data'])
    try:
        remove(data, config['stage'])
        os.mkdir(config['stage'], 0o755, dir_fd=data)
        base = open_directory(config['stage'], data)
        try:
            os.mkdir('new', 0o755, dir_fd=base)
        finally:
            os.close(base)
        target = os.path.join(config['data'], config['stage'], 'new')
        if copy_tree(os.path.join(config['backup'], 'files'), target, config, config['owner'])[0] != stored:
            refuse('BACKUP_INVALID', 'the stored backup was damaged')
    finally:
        os.close(data)
    os.sync()
    return {'staged': True}

def swap(config):
    # Puts what was staged into the place of the data. Each step leaves what the
    # next time goes on from, wherever the last one ended.
    data = open_directory(config['data'])
    try:
        if not exists(data, config['stage']):
            return {'done': True}
        base = open_directory(config['stage'], data)
        try:
            if exists(base, 'new'):
                # All that there is in the place is of before.
                if not exists(base, 'old'):
                    os.mkdir('old', 0o755, dir_fd=base)
                old = open_directory('old', base)
                try:
                    with os.scandir(data) as entries:
                        names = [entry.name for entry in entries if entry.name != config['stage']]
                    for name in names:
                        os.rename(name, name, src_dir_fd=data, dst_dir_fd=old)
                    os.fsync(old)
                finally:
                    os.close(old)
                os.fsync(data)
                os.rename('new', 'moving', src_dir_fd=base, dst_dir_fd=base)
                os.fsync(base)
            if exists(base, 'moving'):
                # All that there is in the place is of the backup.
                moving = open_directory('moving', base)
                try:
                    with os.scandir(moving) as entries:
                        names = [entry.name for entry in entries]
                    for name in names:
                        os.rename(name, name, src_dir_fd=moving, dst_dir_fd=data)
                finally:
                    os.close(moving)
                os.fsync(data)
                os.rmdir('moving', dir_fd=base)
                os.fsync(base)
        finally:
            os.close(base)
        remove(data, config['stage'])
        os.fsync(data)
    finally:
        os.close(data)
    return {'done': True}

def discard(config):
    data = open_directory(config['data'])
    try:
        remove(data, config['stage'])
        os.fsync(data)
    finally:
        os.close(data)
    return {'done': True}

def space(config):
    return {'free': free(config['path'])}

def act(config):
    try:
        return {'backup': backup, 'stage': stage, 'swap': swap, 'discard': discard, 'space': space, 'need': need}[config['action']](config)
    except OSError as error:
        if error.errno in (errno.ENOSPC, errno.EDQUOT):
            full(config['reserve'])
        raise
run(act)
`
