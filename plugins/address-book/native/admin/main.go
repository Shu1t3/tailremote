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

func assign(d book.Device, existing bool) error {
	var old string
	var err error
	if existing {
		old, err = secret("Текущий PIN: ")
		if err != nil || old == "" {
			return errors.New("смена отменена")
		}
	}
	pin, err := secret("Новый PIN клиента, шесть цифр (Enter для отмены): ")
	if err != nil {
		return err
	}
	if pin == "" {
		fmt.Println("PIN не изменён. Продолжить можно командой pin.")
		return nil
	}
	repeat, err := secret("Повторите PIN: ")
	if err != nil {
		return err
	}
	if err = d.PIN(pin, repeat, old); err != nil {
		return err
	}
	fmt.Println("PIN сохранён.")
	return nil
}

func enable(d book.Device, e book.Endpoint, marker string) error {
	id, portal, err := d.Begin(e)
	if err != nil {
		return err
	}
	fmt.Println("Откройте ссылку в браузере и подтвердите вход с PIN этого компьютера в течение двух минут.")
	fmt.Println(portal)
	for limit := time.Now().Add(120 * time.Second); time.Now().Before(limit); {
		time.Sleep(2 * time.Second)
		result, err := d.Redeem(id)
		if err != nil {
			return err
		}
		if result.Pending {
			continue
		}
		if err = d.EndTest(result.LeaseID); err != nil {
			return err
		}
		f, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		if err = f.Close(); err != nil {
			return err
		}
		fmt.Println("Обязательный контроль включён. Запустите хост заново.")
		return nil
	}
	return errors.New("время проверки истекло")
}

func run() error {
	def, err := defaultDir()
	if err != nil {
		return err
	}
	dir := flag.String("dir", def, "каталог хоста")
	mode := flag.String("mode", "tailscale", "tailscale или server (Windows)")
	server := flag.String("server", "", "HTTPS-адрес адресной книги")
	host := flag.String("host", "", "HTTPS-адрес этого хоста Tailscale с портом")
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
		if runtime.GOOS != "windows" {
			return errors.New("Windows only")
		}
		return serverCommand(cmd, *dir, *server, *name, *emergency)
	}
	if *mode != "tailscale" {
		return errors.New("неизвестный режим")
	}
	marker := filepath.Join(*dir, "managed")
	if runtime.GOOS == "windows" {
		if _, err := os.Lstat(filepath.Join(*dir, "server-v2")); !errors.Is(err, os.ErrNotExist) {
			return errors.New("используйте -mode server")
		}
		if raw, err := os.ReadFile(marker); len(raw) != 0 || (err != nil && !errors.Is(err, os.ErrNotExist)) {
			return errors.New("используйте -mode server")
		}
	}
	_, statErr := os.Lstat(marker)
	managed := !errors.Is(statErr, os.ErrNotExist)
	if cmd == "register" && managed {
		return errors.New("сначала снимите обязательный контроль")
	}
	if cmd == "register" || cmd == "enable" || cmd == "pin" {
		e, err := book.Tailnet(*host)
		if err != nil {
			return err
		}
		if cmd == "register" {
			if *name == "" {
				return errors.New("укажите -name")
			}
			if _, err = book.Origin(*server); err != nil {
				return err
			}
			password, err := secret("Общий пароль или PIN сервера: ")
			if err != nil {
				return err
			}
			d, state, err := book.Register(*dir, *server, runtime.GOOS, *name, "trbook/1", password, e)
			if err != nil {
				return err
			}
			fmt.Println("ID регистрации:", d.ID)
			if !state.PinSet {
				return assign(d, false)
			}
			return nil
		}
		d, err := book.Load(*dir)
		if err != nil {
			return err
		}
		report, err := d.Heartbeat(e, "trbook/1")
		if err != nil {
			return err
		}
		if cmd == "pin" {
			return assign(d, report.PinSet)
		}
		if managed || !report.PinSet || report.PendingHost != "" {
			return errors.New("проверьте режим хоста, назначение PIN и подтверждение адреса")
		}
		return enable(d, e, marker)
	}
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
