//go:build !windows && !darwin

package main

import "errors"

func githubUpdate() error { return errors.New("use check/apply for Linux packages") }
