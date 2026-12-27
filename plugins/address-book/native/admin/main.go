// trbook-admin operates on the local host only. No secret is accepted as an argument.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	book "github.com/Shu1t3/tailremote/plugins/address-book/native"
	"golang.org/x/term"
)

var gui = func(string) error { return errors.New("Windows only") }

func secret(prompt string) (string, error) {
	fmt.Print(prompt)
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	return string(b), err
}

func run() error {
	def, err := defaultDir()
	if err != nil {
		return err
	}
	dir := flag.String("dir", def, "каталог хоста")
	mode := flag.String("mode", "server", "server или legacy (только снятие прежнего контроля)")
	server := flag.String("server", "", "HTTPS-адрес адресной книги")
	name := flag.String("name", "", "имя компьютера")
	emergency := flag.Bool("offline", false, "разрешить локальное снятие контроля без ответа сервера с записью в журнал")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "trbook-admin [параметры] register|pin|enable|disable|revoke|status|gui|migrate|rollback\nПеред сменой режима остановите хост, включая службу.")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		return errors.New("укажите одну команду")
	}
	cmd := flag.Arg(0)
	if !filepath.IsAbs(*dir) {
		return errors.New("требуется абсолютный путь")
	}
	if err = prepare(*dir); err != nil {
		return err
	}
	if cmd == "gui" {
		return gui(*dir)
	}
	if *mode == "server" {
		if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
			return errors.New("Windows or Linux only")
		}
		return serverCommand(cmd, *dir, *server, *name, *emergency)
	}
	if *mode != "legacy" {
		return errors.New("неизвестный режим")
	}
	marker := filepath.Join(*dir, "managed")
	if err := requireStopped(); err != nil {
		return err
	}
	release, err := book.AcquireServer(*dir)
	if err != nil {
		return err
	}
	defer release()
	if _, err := os.Lstat(filepath.Join(*dir, "server-v2")); !errors.Is(err, os.ErrNotExist) {
		return errors.New("используйте -mode server")
	}
	if raw, err := os.ReadFile(marker); len(raw) != 0 || (err != nil && !errors.Is(err, os.ErrNotExist)) {
		return errors.New("используйте -mode server")
	}
	_, statErr := os.Lstat(marker)
	managed := !errors.Is(statErr, os.ErrNotExist)
	if cmd != "disable" && cmd != "revoke" {
		return errors.New("неизвестная команда")
	}
	if cmd == "disable" && !managed {
		return errors.New("контроль не включён")
	}
	d, err := book.Load(*dir)
	if err == nil {
		err = d.Revoke()
	}
	if err != nil {
		if cmd != "disable" || !*emergency {
			return err
		}
		record := fmt.Sprintf("%s local-recovery %s\n", time.Now().UTC().Format(time.RFC3339), d.ID)
		if err = os.WriteFile(filepath.Join(*dir, fmt.Sprintf("recovery-%d.log", time.Now().UnixNano())), []byte(record), 0600); err != nil {
			return err
		}
		fmt.Println("Проверьте отзыв регистрации на сервере:", d.ID)
	}
	if cmd == "disable" || !managed {
		if err = os.Remove(filepath.Join(*dir, "device.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if cmd == "disable" {
		if err = os.Remove(marker); err != nil {
			return err
		}
		fmt.Println("Контроль снят. При следующем запуске действуют штатные правила доступа, включая LAN.")
	}
	return nil
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
