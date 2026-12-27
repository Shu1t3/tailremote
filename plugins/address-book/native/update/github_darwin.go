package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Selected by the packager, never by a remote manifest.
var macFormat = "zip"

func offerDMG(exe, file string) error {
	if !idle(exe) {
		return errors.New("host unavailable or in session")
	}
	const prompt = `on run argv
        display dialog ("Подпись обновления проверена." & return & item 1 of argv & return & "После открытия образа завершите TailRemote и перетащите приложение в «Программы» с заменой.") with title "TailRemote" buttons {"Позже", "Открыть DMG"} default button 2 cancel button 1 giving up after 300
        if gave up of result then error number -128
    end run`
	if err := exec.Command("/usr/bin/osascript", "-e", prompt, filepath.Base(file)).Run(); err != nil {
		return err
	}
	if !idle(exe) {
		return errors.New("host unavailable or in session")
	}
	// Preserve Gatekeeper checks for the downloaded disk image.
	if err := unix.Setxattr(file, "com.apple.quarantine", []byte("0081;"+strconv.FormatInt(time.Now().Unix(), 16)+";TailRemote;"), 0); err != nil {
		return err
	}
	return exec.Command("/usr/bin/hdiutil", "attach", "-readonly", "-verify", "-autoopen", file).Run()
}

func team(app string) string {
	if exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", app).Run() != nil {
		return ""
	}
	out, err := exec.Command("/usr/bin/codesign", "-dvv", app).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "Authority=Developer ID Application:") ||
		!strings.Contains(string(out), "Identifier=com.reddawn.tailremote\n") {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "TeamIdentifier=") && len(line) == 25 {
			return line
		}
	}
	return ""
}

func githubUpdate() error {
	me, err := os.Executable()
	if err != nil {
		return err
	}
	app := filepath.Clean(filepath.Join(filepath.Dir(me), "../.."))
	home, err := os.UserHomeDir()
	if err != nil || os.Geteuid() == 0 || (app != "/Applications/TailRemote.app" && app != filepath.Join(home, "Applications/TailRemote.app")) {
		return errors.New("install in Applications first")
	}
	exe := filepath.Join(app, "Contents/MacOS/TailRemote")
	if macFormat == "dmg" {
		if !idle(exe) {
			return errors.New("host unavailable or in session")
		}
		return fromGitHub("", app, ".dmg", func(file string) error { return offerDMG(exe, file) })
	}
	parent := filepath.Dir(app)
	identity := team(app)
	if identity == "" || !idle(exe) {
		return errors.New("signed idle host required")
	}
	dir, err := os.Open(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	return fromGitHub(parent, app, ".zip", func(file string) error {
		stage := filepath.Join(filepath.Dir(file), "stage")
		if err := exec.Command("/usr/bin/ditto", "-x", "-k", file, stage).Run(); err != nil {
			return err
		}
		next := filepath.Join(stage, "TailRemote.app")
		if team(next) != identity || exec.Command("/usr/sbin/spctl", "--assess", "--type", "execute", next).Run() != nil {
			return errors.New("new app signature rejected")
		}
		if !idle(exe) || exec.Command(exe, "stop").Run() != nil {
			return errors.New("host unavailable or in session")
		}
		for i := 0; i < 40; i++ {
			err := exec.Command("/usr/bin/pgrep", "-x", "TailRemote").Run()
			if e, ok := err.(*exec.ExitError); ok && e.ExitCode() == 1 {
				if err = unix.RenamexNp(app, next, unix.RENAME_SWAP); err != nil {
					_ = exec.Command("/usr/bin/open", app).Run()
					return err
				}
				cmd := exec.Command(exe, "--headless")
				if cmd.Start() == nil {
					for j := 0; j < 20; j++ {
						time.Sleep(time.Second)
						if exec.Command(exe, "status").Run() == nil {
							return nil
						}
					}
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
				if err = unix.RenamexNp(app, next, unix.RENAME_SWAP); err != nil {
					// Preserve the known working copy outside the temporary directory.
					backup := filepath.Join(parent, "TailRemote-recovery-"+filepath.Base(stage)+"-"+time.Now().Format("20060102150405")+".app")
					if os.Rename(next, backup) != nil {
						return errKeepStage
					}
					return err
				}
				_ = exec.Command("/usr/bin/open", app).Run()
				return errors.New("startup check failed, rolled back")
			}
			time.Sleep(250 * time.Millisecond)
		}
		return errors.New("host still running")
	})
}
