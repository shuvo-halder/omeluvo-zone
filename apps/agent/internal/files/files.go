// Package files implements file-manager operations strictly confined to
// one app volume directory.
//
// Confinement is fd-relative (#78): every operation walks path
// components from an O_NOFOLLOW directory fd of the volume root with
// openat(O_NOFOLLOW), so neither ".." nor a symlink component —
// planted before or swapped in mid-operation by a container process
// sharing the volume — can redirect the root agent outside the
// volume. Symlinked components are refused outright (including ones
// pointing back inside); the previous resolve-then-open-by-path
// approach had a TOCTOU window between the symlink check and the
// open. Reads additionally require a regular file opened with
// O_NONBLOCK + fstat, so a FIFO/device cannot block the agent, and
// are bounded with LimitReader.
package files

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	MaxTextBytes   = 1 << 20  // editor read/write limit
	MaxUploadBytes = 50 << 20 // upload/download limit
)

var ErrEscape = errors.New("path escapes the app volume")

// Entry is one directory listing row.
type Entry struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"` // volume-relative, slash separated
	IsDir   bool      `json:"is_dir"`
	Size    int64     `json:"size"`
	Mode    string    `json:"mode"`
	ModTime time.Time `json:"mod_time"`
}

// Root is a confined volume directory.
type Root struct {
	dir string // absolute, symlink-resolved
}

// Open resolves and validates the volume root.
func Open(dir string) (*Root, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}
	return &Root{dir: abs}, nil
}

// Dir returns the resolved root (agent-internal use: backups).
func (r *Root) Dir() string { return r.dir }

// parseRel splits a panel-supplied relative path into clean
// components (empty for the root itself), rejecting traversal.
func parseRel(rel string) ([]string, error) {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	rel = strings.TrimPrefix(rel, "/")
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			return nil, ErrEscape
		}
	}
	clean := filepath.Clean("/" + rel) // leading / makes .. collapse at root
	if clean == "/" {
		return nil, nil
	}
	parts := strings.Split(strings.TrimPrefix(clean, "/"), "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.ContainsRune(part, 0) {
			return nil, ErrEscape
		}
	}
	return parts, nil
}

// Resolve maps a panel-supplied relative path to an absolute path
// inside the root. Retained for display/compat; operations below do
// NOT open by this path (fd-relative walk instead, #78).
func (r *Root) Resolve(rel string) (string, error) {
	parts, err := parseRel(rel)
	if err != nil {
		return "", err
	}
	cur := r.dir
	for _, part := range parts {
		next := filepath.Join(cur, part)
		if info, err := os.Lstat(next); err == nil && info.Mode()&os.ModeSymlink != 0 {
			resolved, err := filepath.EvalSymlinks(next)
			if err != nil || !r.inside(resolved) {
				return "", ErrEscape
			}
			next = resolved
		}
		cur = next
	}
	if !r.inside(cur) {
		return "", ErrEscape
	}
	return cur, nil
}

func (r *Root) inside(p string) bool {
	return p == r.dir || strings.HasPrefix(p, r.dir+string(os.PathSeparator))
}

// Rel returns the volume-relative slash path for display.
func (r *Root) Rel(abs string) string {
	rel, err := filepath.Rel(r.dir, abs)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

const dirFlags = syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC

// openDirFD walks parts from the root fd, openat(O_NOFOLLOW) per
// component. With create, missing components are mkdirat'ed first
// (a raced symlink at that name then fails the O_NOFOLLOW open).
// Caller closes the returned fd.
func (r *Root) openDirFD(parts []string, create bool) (int, error) {
	fd, err := syscall.Open(r.dir, dirFlags, 0)
	if err != nil {
		return -1, err
	}
	for _, part := range parts {
		if create {
			if err := syscall.Mkdirat(fd, part, 0o755); err != nil && err != syscall.EEXIST {
				syscall.Close(fd)
				return -1, err
			}
		}
		next, err := syscall.Openat(fd, part, dirFlags, 0)
		syscall.Close(fd)
		if err != nil {
			if err == syscall.ELOOP {
				return -1, fmt.Errorf("%w: %q is a symlink", ErrEscape, part)
			}
			return -1, err
		}
		fd = next
	}
	return fd, nil
}

// parentFD returns the fd of the target's parent directory plus the
// final component. parts must be non-empty.
func (r *Root) parentFD(parts []string, create bool) (int, string, error) {
	fd, err := r.openDirFD(parts[:len(parts)-1], create)
	if err != nil {
		return -1, "", err
	}
	return fd, parts[len(parts)-1], nil
}

// openRegular opens the target O_NOFOLLOW|O_NONBLOCK relative to its
// parent fd and requires a regular file (FIFO/device/socket/dir and
// symlinks are refused; O_NONBLOCK means even the open cannot hang
// on a FIFO). Caller closes the file.
func (r *Root) openRegular(parts []string) (*os.File, fs.FileInfo, error) {
	if len(parts) == 0 {
		return nil, nil, fmt.Errorf("path is a directory")
	}
	dirFD, base, err := r.parentFD(parts, false)
	if err != nil {
		return nil, nil, err
	}
	defer syscall.Close(dirFD)
	fd, err := syscall.Openat(dirFD, base,
		syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		if err == syscall.ELOOP {
			return nil, nil, fmt.Errorf("%w: %q is a symlink", ErrEscape, base)
		}
		return nil, nil, err
	}
	f := os.NewFile(uintptr(fd), base)
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if info.IsDir() {
		f.Close()
		return nil, nil, fmt.Errorf("path is a directory")
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, nil, fmt.Errorf("not a regular file")
	}
	return f, info, nil
}

// checkWritableTarget verifies an existing target (if any) under
// dirFD is a regular file we may replace, returning its mode.
// Symlinks/dirs/FIFOs are refused so a planted link cannot redirect
// the atomic rename's destination semantics.
func checkWritableTarget(dirFD int, base string) (fs.FileMode, bool, error) {
	fd, err := syscall.Openat(dirFD, base,
		syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		if err == syscall.ENOENT {
			return 0o644, false, nil
		}
		if err == syscall.ELOOP {
			return 0, false, fmt.Errorf("%w: %q is a symlink", ErrEscape, base)
		}
		return 0, false, err
	}
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return 0, false, err
	}
	switch st.Mode & syscall.S_IFMT {
	case syscall.S_IFREG:
		return fs.FileMode(st.Mode).Perm(), true, nil
	case syscall.S_IFDIR:
		return 0, false, fmt.Errorf("path is a directory")
	default:
		return 0, false, fmt.Errorf("not a regular file")
	}
}

// List returns sorted entries of a directory.
func (r *Root) List(rel string) ([]Entry, error) {
	parts, err := parseRel(rel)
	if err != nil {
		return nil, err
	}
	fd, err := r.openDirFD(parts, false)
	if err != nil {
		return nil, err
	}
	// File name is only used by DirEntry.Info() (lstat metadata);
	// the entries themselves come from the confined fd.
	dir := os.NewFile(uintptr(fd), filepath.Join(append([]string{r.dir}, parts...)...))
	defer dir.Close()
	items, err := dir.ReadDir(10001) // bounded listing (#78)
	if err != nil && len(items) == 0 {
		return nil, err
	}
	if len(items) > 10000 {
		items = items[:10000]
	}
	out := make([]Entry, 0, len(items))
	for _, item := range items {
		info, err := item.Info()
		if err != nil {
			continue
		}
		childRel := item.Name()
		if base := strings.Trim(rel, "/"); base != "" {
			childRel = base + "/" + item.Name()
		}
		out = append(out, Entry{
			Name: item.Name(), Path: childRel, IsDir: item.IsDir(),
			Size: info.Size(), Mode: info.Mode().Perm().String(), ModTime: info.ModTime().UTC(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// ReadText reads a file for the editor (size-capped, must be valid UTF-8-ish).
func (r *Root) ReadText(rel string) (string, error) {
	parts, err := parseRel(rel)
	if err != nil {
		return "", err
	}
	f, info, err := r.openRegular(parts)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if info.Size() > MaxTextBytes {
		return "", fmt.Errorf("file is %d bytes; editor limit is %d", info.Size(), MaxTextBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxTextBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > MaxTextBytes {
		return "", fmt.Errorf("file exceeds editor limit %d", MaxTextBytes)
	}
	for _, b := range data {
		if b == 0 {
			return "", fmt.Errorf("binary file; use download instead")
		}
	}
	return string(data), nil
}

// writeAtomic replaces base under dirFD via a random-named temp file
// created O_EXCL|O_NOFOLLOW in that directory + renameat (#58).
func writeAtomic(dirFD int, base string, data []byte, mode fs.FileMode) error {
	var tmpName string
	var fd int
	var err error
	for attempt := 0; attempt < 16; attempt++ {
		var rnd [12]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return err
		}
		tmpName = ".oz-tmp-" + hex.EncodeToString(rnd[:])
		fd, err = syscall.Openat(dirFD, tmpName,
			syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
		if err == nil {
			break
		}
		if err != syscall.EEXIST {
			return err
		}
	}
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), tmpName)
	cleanup := func(err error) error {
		f.Close()
		_ = syscall.Unlinkat(dirFD, tmpName)
		return err
	}
	if _, err := f.Write(data); err != nil {
		return cleanup(err)
	}
	if err := f.Chmod(mode); err != nil {
		return cleanup(err)
	}
	if err := f.Sync(); err != nil {
		return cleanup(err)
	}
	if err := f.Close(); err != nil {
		_ = syscall.Unlinkat(dirFD, tmpName)
		return err
	}
	if err := syscall.Renameat(dirFD, tmpName, dirFD, base); err != nil {
		_ = syscall.Unlinkat(dirFD, tmpName)
		return err
	}
	return nil
}

func (r *Root) writeFile(rel string, data []byte, preserveMode bool) error {
	parts, err := parseRel(rel)
	if err != nil {
		return err
	}
	if len(parts) == 0 {
		return fmt.Errorf("path is the volume root")
	}
	dirFD, base, err := r.parentFD(parts, true)
	if err != nil {
		return err
	}
	defer syscall.Close(dirFD)
	mode, _, err := checkWritableTarget(dirFD, base)
	if err != nil {
		return err
	}
	if !preserveMode {
		mode = 0o644
	}
	return writeAtomic(dirFD, base, data, mode)
}

// WriteText writes editor content (size-capped), preserving existing mode.
func (r *Root) WriteText(rel, content string) error {
	if len(content) > MaxTextBytes {
		return fmt.Errorf("content exceeds editor limit %d", MaxTextBytes)
	}
	return r.writeFile(rel, []byte(content), true)
}

// Upload writes raw bytes (size-capped by caller + here).
func (r *Root) Upload(rel string, data []byte) error {
	if len(data) > MaxUploadBytes {
		return fmt.Errorf("upload exceeds %d bytes", MaxUploadBytes)
	}
	return r.writeFile(rel, data, false)
}

// Download reads raw bytes (size-capped).
func (r *Root) Download(rel string) ([]byte, error) {
	parts, err := parseRel(rel)
	if err != nil {
		return nil, err
	}
	f, info, err := r.openRegular(parts)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info.Size() > MaxUploadBytes {
		return nil, fmt.Errorf("file exceeds download limit %d", MaxUploadBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxUploadBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxUploadBytes {
		return nil, fmt.Errorf("file exceeds download limit %d", MaxUploadBytes)
	}
	return data, nil
}

// unlinkatFlags is unlinkat(2) with flags (AT_REMOVEDIR); the stdlib
// syscall.Unlinkat wrapper has no flags parameter.
func unlinkatFlags(dirFD int, name string, flags int) error {
	p, err := syscall.BytePtrFromString(name)
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall(syscall.SYS_UNLINKAT,
		uintptr(dirFD), uintptr(unsafe.Pointer(p)), uintptr(flags))
	if errno != 0 {
		return errno
	}
	return nil
}

const atRemoveDir = 0x200 // AT_REMOVEDIR

// deleteTreeAt removes everything under dirFD (already open,
// O_NOFOLLOW), fd-relative throughout: subdirectories are opened
// O_NOFOLLOW and recursed; symlinks/FIFOs/files are unlinkat'ed
// (a symlink is removed itself, never followed).
func deleteTreeAt(dirFD int) error {
	// Dup the fd for the File wrapper: os.NewFile takes ownership
	// (and a GC finalizer), which must not close the caller's fd.
	dupFD, err := syscall.Dup(dirFD)
	if err != nil {
		return err
	}
	dir := os.NewFile(uintptr(dupFD), ".")
	items, err := dir.ReadDir(-1)
	dir.Close()
	if err != nil {
		return err
	}
	if len(items) > 1_000_000 {
		return fmt.Errorf("directory too large to delete via file manager")
	}
	for _, item := range items {
		name := item.Name()
		childFD, err := syscall.Openat(dirFD, name, dirFlags, 0)
		if err == nil {
			err = deleteTreeAt(childFD)
			syscall.Close(childFD)
			if err != nil {
				return err
			}
			if err := unlinkatFlags(dirFD, name, atRemoveDir); err != nil {
				return err
			}
			continue
		}
		if err != syscall.ENOTDIR && err != syscall.ELOOP {
			return err
		}
		if err := syscall.Unlinkat(dirFD, name); err != nil {
			return err
		}
	}
	return nil
}

// Delete removes a file or directory tree (never the root itself).
// A symlink target is unlinked itself, never followed.
func (r *Root) Delete(rel string) error {
	parts, err := parseRel(rel)
	if err != nil {
		return err
	}
	if len(parts) == 0 {
		return fmt.Errorf("cannot delete the volume root")
	}
	dirFD, base, err := r.parentFD(parts, false)
	if err != nil {
		return err
	}
	defer syscall.Close(dirFD)
	childFD, err := syscall.Openat(dirFD, base, dirFlags, 0)
	if err == nil {
		err = deleteTreeAt(childFD)
		syscall.Close(childFD)
		if err != nil {
			return err
		}
		return unlinkatFlags(dirFD, base, atRemoveDir)
	}
	if err != syscall.ENOTDIR && err != syscall.ELOOP {
		return err
	}
	return syscall.Unlinkat(dirFD, base)
}

// Rename moves within the volume.
func (r *Root) Rename(from, to string) error {
	srcParts, err := parseRel(from)
	if err != nil {
		return err
	}
	dstParts, err := parseRel(to)
	if err != nil {
		return err
	}
	if len(srcParts) == 0 || len(dstParts) == 0 {
		return fmt.Errorf("cannot rename the volume root")
	}
	srcFD, srcBase, err := r.parentFD(srcParts, false)
	if err != nil {
		return err
	}
	defer syscall.Close(srcFD)
	dstFD, dstBase, err := r.parentFD(dstParts, true)
	if err != nil {
		return err
	}
	defer syscall.Close(dstFD)
	// Destination must not exist (including as a symlink).
	if fd, err := syscall.Openat(dstFD, dstBase,
		syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0); err == nil {
		syscall.Close(fd)
		return fmt.Errorf("destination already exists")
	} else if err == syscall.ELOOP {
		return fmt.Errorf("destination already exists")
	} else if err != syscall.ENOENT {
		return err
	}
	return syscall.Renameat(srcFD, srcBase, dstFD, dstBase)
}

// Mkdir creates a directory (parents included).
func (r *Root) Mkdir(rel string) error {
	parts, err := parseRel(rel)
	if err != nil {
		return err
	}
	if len(parts) == 0 {
		return fmt.Errorf("already exists")
	}
	fd, err := r.openDirFD(parts, true)
	if err != nil {
		return err
	}
	return syscall.Close(fd)
}

// --- chunked transfer (audit #69) -------------------------------------
//
// The agent WebSocket read limit is 8 MiB, so the panel moves large
// files in 768 KiB chunks. Upload chunks append to a temp file in the
// target directory (O_EXCL|O_NOFOLLOW via a directory fd, like
// writeAtomic, so a planted symlink cannot redirect the write);
// the final chunk renames it into place atomically. Download chunks
// are offset reads.

const MaxChunkBytes = 768 << 10

func uploadTempName(uploadID string) string {
	sum := sha256.Sum256([]byte(uploadID))
	return ".oz-upload-" + hex.EncodeToString(sum[:8])
}

// UploadChunk appends one chunk at offset (must equal the bytes
// already received). final renames the temp file over rel. Returns
// the total bytes received so far.
func (r *Root) UploadChunk(rel, uploadID string, offset int64, data []byte, final bool) (int64, error) {
	if uploadID == "" {
		return 0, fmt.Errorf("upload_id required")
	}
	if len(data) > MaxChunkBytes {
		return 0, fmt.Errorf("chunk exceeds %d bytes", MaxChunkBytes)
	}
	if offset < 0 || offset+int64(len(data)) > MaxUploadBytes {
		return 0, fmt.Errorf("upload exceeds %d bytes", MaxUploadBytes)
	}
	parts, err := parseRel(rel)
	if err != nil {
		return 0, err
	}
	if len(parts) == 0 {
		return 0, fmt.Errorf("path is the volume root")
	}
	dirFD, base, err := r.parentFD(parts, true)
	if err != nil {
		return 0, err
	}
	defer syscall.Close(dirFD)
	if _, _, err := checkWritableTarget(dirFD, base); err != nil {
		return 0, err
	}
	tmpName := uploadTempName(uploadID)
	flags := syscall.O_WRONLY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	if offset == 0 {
		flags |= syscall.O_CREAT | syscall.O_EXCL
	}
	fd, err := syscall.Openat(dirFD, tmpName, flags, 0o600)
	if err != nil {
		return 0, err
	}
	f := os.NewFile(uintptr(fd), tmpName)
	fail := func(err error) (int64, error) {
		f.Close()
		_ = syscall.Unlinkat(dirFD, tmpName)
		return 0, err
	}
	info, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	if !info.Mode().IsRegular() {
		return fail(fmt.Errorf("upload temp is not a regular file"))
	}
	if info.Size() != offset {
		return fail(fmt.Errorf("upload chunk offset %d, have %d bytes", offset, info.Size()))
	}
	if _, err := f.WriteAt(data, offset); err != nil {
		return fail(err)
	}
	total := offset + int64(len(data))
	if !final {
		return total, f.Close()
	}
	if err := f.Chmod(0o644); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		_ = syscall.Unlinkat(dirFD, tmpName)
		return 0, err
	}
	if err := syscall.Renameat(dirFD, tmpName, dirFD, base); err != nil {
		_ = syscall.Unlinkat(dirFD, tmpName)
		return 0, err
	}
	return total, nil
}

// AbortUpload removes a partial chunked-upload temp file.
func (r *Root) AbortUpload(rel, uploadID string) error {
	parts, err := parseRel(rel)
	if err != nil {
		return err
	}
	if len(parts) == 0 {
		return fmt.Errorf("path is the volume root")
	}
	dirFD, _, err := r.parentFD(parts, false)
	if err != nil {
		return err
	}
	defer syscall.Close(dirFD)
	if err := syscall.Unlinkat(dirFD, uploadTempName(uploadID)); err != nil && err != syscall.ENOENT {
		return err
	}
	return nil
}

// DownloadChunk reads up to limit bytes at offset. Returns the chunk,
// the total file size and whether offset+len(chunk) reached EOF.
func (r *Root) DownloadChunk(rel string, offset, limit int64) ([]byte, int64, bool, error) {
	if offset < 0 {
		return nil, 0, false, fmt.Errorf("negative offset")
	}
	if limit <= 0 || limit > MaxChunkBytes {
		limit = MaxChunkBytes
	}
	parts, err := parseRel(rel)
	if err != nil {
		return nil, 0, false, err
	}
	f, info, err := r.openRegular(parts)
	if err != nil {
		return nil, 0, false, err
	}
	defer f.Close()
	if info.Size() > MaxUploadBytes {
		return nil, 0, false, fmt.Errorf("file exceeds download limit %d", MaxUploadBytes)
	}
	if offset > info.Size() {
		return nil, 0, false, fmt.Errorf("offset beyond end of file")
	}
	buf := make([]byte, limit)
	n, err := f.ReadAt(buf, offset)
	if err != nil && err != io.EOF {
		return nil, 0, false, err
	}
	return buf[:n], info.Size(), offset+int64(n) >= info.Size(), nil
}
