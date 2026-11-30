//go:build !unix

package gitexec

import "os/exec"

// setProcessGroup is a no-op where process groups are not available; the
// default cancellation kills git, and WaitDelay bounds the wait for helpers.
func setProcessGroup(cmd *exec.Cmd) {}
