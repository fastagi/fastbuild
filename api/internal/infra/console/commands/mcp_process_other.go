//go:build !unix

package commands

import "os/exec"

// isolateProcessGroup keeps the default cancellation, which kills the child itself; WaitDelay
// then releases the server from any descendant that still holds a pipe.
func isolateProcessGroup(*exec.Cmd) {}
