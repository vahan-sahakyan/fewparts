// Package jsonl keeps conversations as text: a file for each day, and a line of JSON for each message.
// So every tool that reads text can look into them, and none is needed to throw them away.
package jsonl

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

// Files implements core.Log. Several programs may use the same directory.
type Files struct {
	Dir  string // only the owner can read what is in it
	Days int    // how long to keep a file, or Forever. 0 writes nothing new, and leaves alone what is there

	mu  sync.Mutex
	day string           // when old files were looked for
	now func() time.Time // for the tests
}

// Forever is for Files.Days: only what the person forgets goes.
const Forever = -1

const (
	ending  = ".jsonl"
	rewrite = "rewrite.tmp" // always the same name, so that a crash leaves no more than one
)

func (f *Files) Write(e core.Entry) error {
	if f.Days == 0 {
		return nil
	}
	var line bytes.Buffer
	enc := json.NewEncoder(&line)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(e); err != nil {
		return err
	}
	return f.locked(func() error {
		// The day of writing and not e.At, so that the files and their lines are in the order in which things happened.
		today := f.today().Format(time.DateOnly)
		if f.day != today {
			if err := f.clean(); err != nil {
				return err
			}
			f.day = today
		}
		file, err := os.OpenFile(filepath.Join(f.Dir, today+ending), os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		// A crash can leave half a line. It must not take this one with it.
		if size, err := file.Seek(0, io.SeekEnd); err == nil && size > 0 {
			end := make([]byte, 1)
			if _, err := file.ReadAt(end, size-1); err == nil && end[0] != '\n' {
				line = *bytes.NewBuffer(append([]byte{'\n'}, line.Bytes()...))
			}
		}
		_, err = file.Write(line.Bytes())
		return errors.Join(err, file.Close())
	})
}

func (f *Files) Forget(i core.Item) (gone int, err error) {
	err = f.locked(func() error {
		paths, err := f.files()
		if err != nil {
			return err
		}
		erase := core.Erasing(i)
		drop := make([]map[int]bool, len(paths)) // the numbers of lines, because there can be years of files
		for n, path := range paths {
			drop[n] = map[int]bool{}
			number := -1
			old, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for line := range bytes.Lines(old) {
				number++
				var e core.Entry
				// What can't be read may be about the item, too.
				if json.Unmarshal(line, &e) != nil || erase(e) {
					drop[n][number] = true
				}
			}
			gone += len(drop[n])
		}
		// The newest first. After a crash, the older files still show what has to go in the newer ones.
		for n, path := range slices.Backward(paths) {
			if len(drop[n]) == 0 {
				continue
			}
			old, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			var left []byte
			number := -1
			for line := range bytes.Lines(old) {
				if number++; !drop[n][number] {
					left = append(left, line...)
				}
			}
			if err := f.replace(path, left); err != nil {
				return err
			}
		}
		return nil
	})
	return gone, err
}

// replace writes a file again. The old one is there until the new one is complete.
func (f *Files) replace(path string, text []byte) error {
	if len(text) == 0 {
		return os.Remove(path)
	}
	next := filepath.Join(f.Dir, rewrite)
	if err := os.Remove(next); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(next, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(text)
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(next, path)
}

// clean takes out the files that are too old, and what a crash left.
func (f *Files) clean() error {
	if err := os.Remove(filepath.Join(f.Dir, rewrite)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if f.Days == Forever {
		return nil
	}
	paths, err := f.files()
	if err != nil {
		return err
	}
	oldest := f.today().AddDate(0, 0, 1-f.Days).Format(time.DateOnly) // today is one of the days
	for _, path := range paths {
		if strings.TrimSuffix(filepath.Base(path), ending) < oldest {
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}
	return nil
}

// files are those with a day for a name, oldest first. Whatever else lies there isn't ours.
func (f *Files) files() ([]string, error) {
	entries, err := os.ReadDir(f.Dir) // sorted by name
	if err != nil {
		return nil, err
	}
	entries = slices.DeleteFunc(entries, func(e os.DirEntry) bool {
		day, ok := strings.CutSuffix(e.Name(), ending)
		_, err := time.Parse(time.DateOnly, day)
		return !ok || err != nil
	})
	var paths []string
	for _, e := range entries {
		paths = append(paths, filepath.Join(f.Dir, e.Name()))
	}
	return paths, nil
}

func (f *Files) today() time.Time {
	if f.now != nil {
		return f.now()
	}
	return time.Now()
}

// locked keeps everyone else out: a line that is written while Forget rewrites the file would be lost.
func (f *Files) locked(do func() error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.MkdirAll(f.Dir, 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(f.Dir, ".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer file.Close() // this unlocks it, also after a crash
	if err := lock(file); err != nil {
		return err
	}
	return do()
}
