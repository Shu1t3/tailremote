package main

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Both values are pinned at build time. Never bootstrap trust from a release.
var errKeepStage = errors.New("recovery required, preserving update stage")
var publicHex, installedSequence string

const releases = "/Shu1t3/tailremote/releases/"
const latest = "https://github.com" + releases + "latest/download/"

func releaseRedirect(req *http.Request, via []*http.Request) error {
	if len(via) == 0 || len(via) > 3 || !strings.HasPrefix(via[0].URL.String(), latest) ||
		req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Fragment != "" {
		return http.ErrUseLastResponse
	}
	switch req.URL.Host {
	case "github.com":
		if strings.HasPrefix(req.URL.Path, releases+"download/") && !strings.Contains(req.URL.Path, "..") {
			return nil
		}
	case "release-assets.githubusercontent.com", "objects.githubusercontent.com":
		return nil
	}
	return http.ErrUseLastResponse
}

func idle(exe string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, exe, "status").Output()
	if err != nil {
		return false
	}
	found := false
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == "Sessions:" {
			if found || len(fields) != 2 || fields[1] != "none" {
				return false
			}
			found = true
		}
	}
	return found
}

// The signed installed binary provides the sequence floor even on first run.
// New versions carry their own floor. A failed install leaves the old one.
func fromGitHub(parent, target, suffix string, install func(string) error) error {
	key, err := hex.DecodeString(publicHex)
	if err != nil || len(key) != 32 {
		return errors.New("missing release public key")
	}
	if _, err = number(installedSequence); err != nil {
		return err
	}
	state, err := os.MkdirTemp(parent, ".tailremote-release-")
	if err != nil {
		return err
	}
	defer func() {
		if !errors.Is(err, errKeepStage) {
			os.RemoveAll(state)
		}
	}()
	pub := filepath.Join(state, "public.key")
	if err = writeNew(pub, key); err != nil {
		return err
	}
	if err = writeNew(filepath.Join(state, "sequence"), []byte(installedSequence)); err != nil {
		return err
	}
	url := latest + runtime.GOOS + "-" + runtime.GOARCH + ".json"
	err = check(http.DefaultClient, url, pub, state, target, func(file string) error {
		if !strings.HasSuffix(file, suffix) {
			return errors.New("wrong installer format")
		}
		return install(file)
	})
	return err
}
