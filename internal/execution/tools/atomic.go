package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// contentHash returns the SHA-256 identity of a byte slice.
func contentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// verifySourceBytes checks that the live file still holds the bytes a mutation
// was planned against. A mismatch means the source changed between the read
// and the write (another tool, a concurrent process, or the host), so applying
// the patch would silently overwrite an unseen edit.
func verifySourceBytes(path string, before []byte, existed bool) error {
	current, err := os.ReadFile(path)
	if !existed {
		if err == nil {
			return fmt.Errorf("the target was created while the mutation was being planned (found sha256 %s); re-read the target and retry", contentHash(current))
		}
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read target: %w", err)
	}
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("the target was removed while the mutation was being planned; re-read the workspace and retry")
		}
		return fmt.Errorf("read target: %w", err)
	}
	expected, actual := contentHash(before), contentHash(current)
	if expected != actual {
		return fmt.Errorf("the source changed on disk since it was read (expected sha256 %s, found %s); re-read the target and retry with a fresh anchor", expected, actual)
	}
	return nil
}

// atomicReplaceVerified writes updated bytes through a same-directory temp
// file and rename, after proving the target still matches before and the
// written bytes match their recorded hash. When post-write verification
// fails, the previous bytes are restored and the error is returned.
func atomicReplaceVerified(path string, before []byte, existed bool, updated []byte, mode fs.FileMode) (string, error) {
	if err := verifySourceBytes(path, before, existed); err != nil {
		return "", err
	}
	if mode == 0 {
		mode = 0o644
	}
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".ohgo-mut-*")
	if err != nil {
		return "", fmt.Errorf("create temporary file: %w", err)
	}
	name := temp.Name()
	cleanup := func() { _ = os.Remove(name) }
	if _, err := temp.Write(updated); err != nil {
		_ = temp.Close()
		cleanup()
		return "", fmt.Errorf("write temporary file: %w", err)
	}
	if err := temp.Chmod(mode); err != nil {
		_ = temp.Close()
		cleanup()
		return "", fmt.Errorf("set file mode: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		cleanup()
		return "", fmt.Errorf("sync temporary file: %w", err)
	}
	if err := temp.Close(); err != nil {
		cleanup()
		return "", fmt.Errorf("close temporary file: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		cleanup()
		return "", fmt.Errorf("replace target: %w", err)
	}
	resultHash := contentHash(updated)
	written, err := os.ReadFile(path)
	if err != nil || contentHash(written) != resultHash {
		// The rename landed bytes that cannot be read back as the intended
		// content. Restore the pre-mutation bytes so a failed verification
		// never leaves a half-applied edit behind.
		_ = restoreAtomic(path, before, existed, mode)
		if err != nil {
			return "", fmt.Errorf("verify written file: %w", err)
		}
		return "", fmt.Errorf("post-write verification failed: written file does not match the expected sha256 %s", resultHash)
	}
	return resultHash, nil
}

// restoreAtomic restores the pre-mutation state after a failed write
// verification. It is best-effort because the original error is the one the
// caller must see.
func restoreAtomic(path string, before []byte, existed bool, mode fs.FileMode) error {
	if !existed {
		return os.Remove(path)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".ohgo-restore-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := temp.Write(before); err != nil {
		_ = temp.Close()
		return err
	}
	_ = temp.Chmod(mode)
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// atomicRemoveVerified deletes a file only when its current content still
// matches the bytes the caller observed.
func atomicRemoveVerified(path string, before []byte) (string, error) {
	if err := verifySourceBytes(path, before, true); err != nil {
		return "", err
	}
	if err := os.Remove(path); err != nil {
		return "", err
	}
	return contentHash(before), nil
}

// modeForPath returns the existing mode for a file, or the default create mode.
func modeForPath(path string) fs.FileMode {
	info, err := os.Stat(path)
	if err != nil {
		return 0o644
	}
	return info.Mode().Perm()
}
