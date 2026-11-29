package envfile

import (
	"os"
	"path/filepath"
)

// writeFile writes an env file, restoring write permission for the duration
// when the file has none and putting the mode back exactly as it was.
//
// A framework may harden its own configuration: Drupal's installer leaves
// settings.php read-only, and its directory too, which is correct for a
// deployed site and is not a reason for lerd to refuse to configure a local
// one. Failing with "permission denied" left the user to chmod by hand, work
// out that lerd had already created the databases, and undo the rest.
//
// The mode is restored even when the write fails, so a file lerd could not
// update is left exactly as hardened as it was found.
func writeFile(path string, data []byte, perm os.FileMode) error {
	// A new file has nothing to lose, and created in place it gets the umask
	// and follows a link that points at nothing yet.
	info, err := os.Stat(path)
	if err != nil {
		return writeInPlace(path, data, perm)
	}
	perm = info.Mode().Perm()
	// The dashboard and the watcher can write the same .env at once; a write in
	// place truncates first, and the other reads it empty and writes back only
	// its own keys. A rename swaps the whole file, so a reader never sees less.
	if err := replaceFile(path, data, perm); err == nil {
		return nil
	}
	return writeInPlace(path, data, perm)
}

// replaceFile writes data beside the existing file path resolves to and renames
// it over that file, so a symlink survives. It fails in a directory lerd
// cannot write.
func replaceFile(path string, data []byte, perm os.FileMode) error {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".lerd-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), perm); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}

func writeInPlace(path string, data []byte, perm os.FileMode) error {
	if perm&0o200 == 0 {
		if _, err := os.Stat(path); err == nil {
			if err := os.Chmod(path, perm|0o200); err != nil {
				return err
			}
			defer func() { _ = os.Chmod(path, perm) }()
		}
	}
	return os.WriteFile(path, data, perm)
}
