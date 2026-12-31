//go:build !unix

package jsonl

import "os"

// lock does nothing here. So only one program at a time should use the directory.
func lock(*os.File) error { return nil }
