//go:build !windows

package main

import "syscall"

// init clears a restrictive umask for this process. As root, the server runs
// as a user of its own, which has to read the build unpacked here; a job's
// umask of 077 would leave it unreadable. Nothing written here is private:
// the data directory is made 0700 by initdb itself.
func init() {
	syscall.Umask(0o022)
}
