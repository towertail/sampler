//go:build !windows

package cleanup

import "syscall"

const noFollow = syscall.O_NOFOLLOW
