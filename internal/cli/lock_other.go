//go:build !unix && !windows

package cli

import "os"

// Platforms without flock run unlocked.
func tryLock(*os.File) error { return nil }

func unlock(*os.File) error { return nil }
