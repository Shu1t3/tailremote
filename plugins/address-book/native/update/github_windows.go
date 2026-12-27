package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

type updates struct{}

func (updates) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	timer := time.NewTimer(5 * time.Minute)
	defer timer.Stop()
	for {
		select {
		case r := <-requests:
			switch r.Cmd {
			case svc.Interrogate:
				status <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				return false, 0
			}
		case <-timer.C:
			// A separate worker lets Windows Installer stop and replace this service.
			go runWorker()
			timer.Reset(6 * time.Hour)
		}
	}
}

// Do not lock the installed updater executable while MSI replaces the service.
func runWorker() {
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return
	}
	dir, err := os.MkdirTemp(root, ".tailremote-worker-")
	if err != nil {
		return
	}
	defer os.RemoveAll(dir)
	me, err := os.Executable()
	if err != nil {
		return
	}
	payload, err := os.ReadFile(me)
	if err != nil {
		return
	}
	worker := filepath.Join(dir, "worker.exe")
	if writeNew(worker, payload) != nil {
		return
	}
	_ = exec.Command(worker, "github").Run()
}
func githubUpdate() error {
	if isService, err := svc.IsWindowsService(); err == nil && isService {
		return svc.Run("TailRemoteUpdate", updates{})
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || !user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		return errors.New("SYSTEM required")
	}
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return err
	}
	target := filepath.Join(root, "TailRemote")
	me, err := os.Executable()
	if err != nil || !strings.EqualFold(filepath.Dir(filepath.Dir(me)), root) || !strings.HasPrefix(filepath.Base(filepath.Dir(me)), ".tailremote-worker-") {
		return errors.New("unexpected install path")
	}
	cli := filepath.Join(target, "tailremote.com")
	if !idle(cli) {
		return errors.New("host unavailable or in session")
	}
	return fromGitHub(root, target, ".msi", func(file string) error {
		system, err := windows.GetSystemDirectory()
		if err != nil {
			return err
		}
		if !idle(cli) {
			return errors.New("host unavailable or in session")
		}
		return exec.Command(filepath.Join(system, "msiexec.exe"), "/i", file, "/qn", "/norestart", "MSIRESTARTMANAGERCONTROL=Disable").Run()
	})
}
