package main

import (
	"errors"
	"fmt"
	"strings"

	book "github.com/Shu1t3/tailremote/plugins/address-book/native"
)

func serverCommand(cmd, dir, server, name string, offline bool) error {
	if cmd != "status" {
		if err := requireStopped(); err != nil {
			return err
		}
	}
	switch cmd {
	case "migrate", "rollback":
		rollback := cmd == "rollback"
		if !rollback && server == "" {
			return errors.New("укажите -server с новым HTTPS-адресом")
		}
		if rollback && server != "" {
			return errors.New("для отката используется сохранённый адрес, уберите -server")
		}
		password, err := secret("Пароль целевого сервера: ")
		if err != nil {
			return err
		}
		err = book.Transition(dir, server, password, rollback, func(m book.Migration) bool {
			fmt.Println(changePrompt(m, rollback))
			fmt.Print("Для подтверждения введите ДА: ")
			var reply string
			_, err := fmt.Scanln(&reply)
			return err == nil && strings.EqualFold(reply, "да")
		})
		if err != nil {
			return err
		}
		if rollback {
			fmt.Println("Восстановлен прежний режим с обязательным PIN. Проверьте Tailscale перед запуском службы.")
		} else {
			fmt.Println("Перенос выполнен. Для проверки PIN и включения контроля выполните trbook-admin.exe -mode server enable.")
		}
		return nil
	case "status":
		if m, err := book.MigrationState(dir); err == nil && m.Pending && m.To != "" {
			fmt.Println("Перенос прерван. Повторите migrate с адресом", m.To, "или восстановите сервер и выполните rollback.")
			return nil
		}
		s, err := book.ServerState(dir)
		if err != nil {
			return err
		}
		fmt.Printf("ID %s · PIN %t · контроль %t\n", s.PublicID, s.PinSet, s.Active)
		return nil
	case "register":
		if name == "" || server == "" {
			return errors.New("укажите -name и -server")
		}
		password, err := secret("Пароль сервера: ")
		if err != nil {
			return err
		}
		info, err := book.RegisterServer(dir, server, name, password)
		if err != nil {
			return err
		}
		fmt.Println("ID:", info.PublicID)
		if info.PinSet {
			return nil
		}
		return assignServer(dir, false)
	case "pin":
		s, err := book.ServerState(dir)
		if err != nil {
			return err
		}
		return assignServer(dir, s.PinSet)
	case "enable":
		err := book.EnableServer(dir, func(url string) {
			fmt.Println("Откройте ссылку и подтвердите вход с PIN:", url)
		}, func() bool {
			fmt.Print("Проверка пройдена. Для включения контроля введите ДА: ")
			var reply string
			_, err := fmt.Scanln(&reply)
			return err == nil && strings.EqualFold(reply, "да")
		})
		if err == nil {
			fmt.Println("Контроль включён. Запустите службу TailRemote.")
		}
		return err
	case "disable":
		err := book.DisableServer(dir, offline)
		if err == nil {
			fmt.Println("Контроль снят. Проверьте отзыв регистрации на сервере. При следующем запуске действуют штатные правила, включая LAN.")
		}
		return err
	case "revoke":
		return book.RevokeServer(dir)
	default:
		return errors.New("неизвестная команда")
	}
}
func assignServer(dir string, existing bool) error {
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
		fmt.Println("PIN не изменён. Продолжить можно командой -mode server pin.")
		return nil
	}
	repeat, err := secret("Повторите PIN: ")
	if err != nil {
		return err
	}
	err = book.ServerPIN(dir, pin, repeat, old)
	if err != nil && !existing && err.Error() == "pin_already_set" {
		return assignServer(dir, true)
	}
	if err == nil {
		fmt.Println("PIN сохранён. Для включения контроля используйте -mode server enable.")
	}
	return err
}

func changePrompt(m book.Migration, rollback bool) string {
	if rollback {
		return "Возврат с " + m.To + " на " + m.From + ". Новый сервер остановлен, прежний сервер восстановлен, отзывы и изменения PIN сверены, Tailscale доступен?"
	}
	return "Перенос с " + m.From + " на " + m.To + ". Резервная копия проверена, прежний сервер остановлен и сессии завершены? После переноса потребуется проверить прежний PIN."
}
