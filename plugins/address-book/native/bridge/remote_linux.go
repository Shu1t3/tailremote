package main

import "os"

// Linux capture runs in the logged-in user’s graphical session.
func serviceAccount() bool { return os.Geteuid() != 0 && os.Getuid() == os.Geteuid() }
