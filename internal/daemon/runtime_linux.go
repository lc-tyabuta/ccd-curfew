package daemon

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sys/unix"
)

type runtimeFiles struct {
	directory string
	dirfd     int
	lockfd    int
	listener  unixListener
	admission chan struct{}
	mu        sync.Mutex
	clients   map[net.Conn]struct{}
	wg        sync.WaitGroup
	closed    bool
}

func openRuntime(uid int) (*runtimeFiles, error) {
	root := os.Getenv("XDG_RUNTIME_DIR")
	if root == "" || !filepath.IsAbs(root) {
		return nil, errors.New("XDG_RUNTIME_DIR must be set to an absolute private directory")
	}
	root = filepath.Clean(root)
	rootfd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("open XDG_RUNTIME_DIR: %w", err)
	}
	defer unix.Close(rootfd)
	if err := verifyRuntimeDirectory(rootfd, uid, false); err != nil {
		return nil, err
	}
	if err := unix.Mkdirat(rootfd, "ccd-curfew", 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
		return nil, err
	}
	dirfd, err := unix.Openat(rootfd, "ccd-curfew", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	if err := verifyRuntimeDirectory(dirfd, uid, true); err != nil {
		unix.Close(dirfd)
		return nil, err
	}
	lockfd, err := unix.Openat(dirfd, "daemon.lock", unix.O_RDWR|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		unix.Close(dirfd)
		return nil, fmt.Errorf("open daemon lock: %w", err)
	}
	if err := verifyRuntimeFile(lockfd, uid); err != nil {
		unix.Close(lockfd)
		unix.Close(dirfd)
		return nil, err
	}
	if err := unix.Flock(lockfd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		unix.Close(lockfd)
		unix.Close(dirfd)
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errors.New("another CCD Curfew daemon is already running")
		}
		return nil, err
	}
	directory := filepath.Join(root, "ccd-curfew")
	socketPath := filepath.Join(directory, runtimeSocketName)
	if err := removeStaleSocket(dirfd, runtimeSocketName, uid); err != nil {
		unix.Close(lockfd)
		unix.Close(dirfd)
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		unix.Close(lockfd)
		unix.Close(dirfd)
		return nil, err
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		listener.Close()
		_ = os.Remove(socketPath)
		unix.Close(lockfd)
		unix.Close(dirfd)
		return nil, err
	}
	return &runtimeFiles{
		directory: directory, dirfd: dirfd, lockfd: lockfd, listener: listener,
		admission: make(chan struct{}, maxClients), clients: make(map[net.Conn]struct{}),
	}, nil
}

func verifyRuntimeDirectory(fd, uid int, private bool) error {
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR || int(stat.Uid) != uid {
		return errors.New("runtime directory type or owner is unsafe")
	}
	permissions := uint32(stat.Mode) & 0o777
	if permissions&0o022 != 0 || private && permissions != 0o700 {
		return errors.New("runtime directory permissions are unsafe")
	}
	return nil
}

func verifyRuntimeFile(fd, uid int) error {
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || int(stat.Uid) != uid || stat.Nlink != 1 || uint32(stat.Mode)&0o777 != 0o600 {
		return errors.New("daemon lock file is unsafe")
	}
	return nil
}

// removeStaleSocket removes a socket that a previous daemon left behind, for
// example after it was killed before it could clean up. The caller must hold
// the daemon lock, so no running daemon owns the entry. It inspects and removes
// the entry relative to the private runtime directory without following a
// symlink, and it refuses anything other than a socket owned by uid.
func removeStaleSocket(dirfd int, name string, uid int) error {
	var stat unix.Stat_t
	err := unix.Fstatat(dirfd, name, &stat, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect daemon socket path: %w", err)
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFSOCK || int(stat.Uid) != uid {
		return errors.New("refusing to replace unsafe daemon socket path")
	}
	if err := unix.Unlinkat(dirfd, name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return fmt.Errorf("remove stale daemon socket: %w", err)
	}
	return nil
}

func (r *runtimeFiles) close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	if r.listener != nil {
		_ = r.listener.Close()
	}
	for connection := range r.clients {
		_ = connection.Close()
	}
	r.mu.Unlock()
	r.wg.Wait()
	if r.directory != "" {
		socketPath := filepath.Join(r.directory, runtimeSocketName)
		if info, err := os.Lstat(socketPath); err == nil && info.Mode()&os.ModeSocket != 0 {
			_ = os.Remove(socketPath)
		}
	}
	if r.lockfd >= 0 {
		_ = unix.Close(r.lockfd)
	}
	if r.dirfd >= 0 {
		_ = unix.Close(r.dirfd)
	}
}

func (r *runtimeFiles) admit(connection net.Conn) bool {
	select {
	case r.admission <- struct{}{}:
	default:
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		<-r.admission
		return false
	}
	r.clients[connection] = struct{}{}
	r.wg.Add(1)
	return true
}

func (r *runtimeFiles) release(connection net.Conn) {
	r.mu.Lock()
	delete(r.clients, connection)
	r.mu.Unlock()
	_ = connection.Close()
	<-r.admission
	r.wg.Done()
}

func peerUID(connection *net.UnixConn) (int, error) {
	raw, err := connection.SyscallConn()
	if err != nil {
		return 0, err
	}
	var credentials *unix.Ucred
	var socketErr error
	if err := raw.Control(func(fd uintptr) {
		credentials, socketErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if socketErr != nil {
		return 0, socketErr
	}
	return int(credentials.Uid), nil
}
