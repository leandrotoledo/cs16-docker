package main

import (
	"os"
	"syscall"
)

func syscallTERM() os.Signal { return syscall.SIGTERM }
