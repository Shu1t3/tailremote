package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	book "github.com/Shu1t3/tailremote/plugins/address-book/native"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func init() { gui = serverPanel }

// The elevated process loads only resources from the installed host. No private
// registration data crosses the boundary to the per-user panel.
var (
	user32    = windows.NewLazySystemDLL("user32.dll")
	dialogBox = user32.NewProc("DialogBoxParamW")
	endDialog = user32.NewProc("EndDialog")
	setItem   = user32.NewProc("SetDlgItemTextW")
	getItem   = user32.NewProc("GetDlgItemTextW")
	item      = user32.NewProc("GetDlgItem")
	show      = user32.NewProc("ShowWindow")
	sendItem  = user32.NewProc("SendDlgItemMessageW")
)

const (
	okButton      = 1
	cancelButton  = 2
	disableButton = 6430
)

func promptBox(text string, style uint32) bool {
	result, _ := windows.MessageBox(0, windows.StringToUTF16Ptr(text), windows.StringToUTF16Ptr("TailRemote · Серверный режим"), style|windows.MB_SETFOREGROUND)
	return result == 6 // IDYES
}
func confirmAction(text string) bool {
	return promptBox(text, windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONWARNING)
}

type form struct {
	title, action   string
	fields, values  [3]string
	pin, canDisable bool
}

func (f *form) ask(resources windows.Handle) (int, error) {
	// Reuse a single Win32 procedure for successive registration and PIN pages.
	currentForm = f
	defer func() { currentForm = nil }()
	answer, _, err := dialogBox.Call(uintptr(resources), 6400, 0, formProc, 0)
	if answer == ^uintptr(0) || answer == 0 {
		return 0, err
	}
	return int(answer), nil
}

var currentForm *form
var formProc = windows.NewCallback(func(h, msg, w, l uintptr) uintptr {
	f := currentForm
	if f == nil {
		return 0
	}
	set := func(id uintptr, text string) {
		setItem.Call(h, id, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(text))))
	}
	hide := func(id uintptr) { child, _, _ := item.Call(h, id); show.Call(child, 0) }
	switch msg {
	case 0x110: // WM_INITDIALOG
		set(6401, f.title)
		set(okButton, f.action)
		if !f.canDisable {
			hide(disableButton)
		}
		for i, name := range f.fields {
			id := uintptr(i)
			if name == "" {
				hide(6410 + id)
				hide(6420 + id)
				continue
			}
			set(6410+id, name)
			if f.pin {
				sendItem.Call(h, 6420+id, 0xcc, 0x25cf, 0) // EM_SETPASSWORDCHAR
			}
			sendItem.Call(h, 6420+id, 0xc5, 1024, 0) // EM_SETLIMITTEXT
			set(6420+id, f.values[i])
		}
		return 1
	case 0x111: // WM_COMMAND
		switch w & 0xffff {
		case okButton:
			for i, name := range f.fields {
				if name == "" {
					continue
				}
				var b [1025]uint16
				id := uintptr(6420 + i)
				getItem.Call(h, id, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
				f.values[i] = windows.UTF16ToString(b[:])
				clear(b[:])
				set(id, "")
			}
		case disableButton:
			if !f.canDisable {
				return 0
			}
		case cancelButton:
		default:
			return 0
		}
		endDialog.Call(h, w&0xffff)
		return 1
	}
	return 0
})

func serverPanel(dir string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err := manageService(dir)
	if err != nil {
		promptBox(err.Error(), windows.MB_ICONERROR)
	}
	return err
}

func manageService(dir string) error {
	if _, err := book.MigrationState(dir); err != nil {
		if _, err = os.Lstat(filepath.Join(dir, "device.json")); !errors.Is(err, os.ErrNotExist) {
			return errors.New("Нужны действующая управляемая регистрация с PIN и доступ к локальному ключу. Настройки не изменены.")
		}
		if data, err := os.ReadFile(filepath.Join(dir, "managed")); !errors.Is(err, os.ErrNotExist) && (err != nil || string(data) != "server-v2") {
			return errors.New("Режим доступа несовместим с этой регистрацией. Проверьте конфигурацию службы.")
		}
	}
	path, err := os.Executable()
	if err != nil {
		return err
	}
	path = filepath.Join(filepath.Dir(path), "TailRemote.exe")
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	service, err := manager.OpenService("TailRemote")
	if err != nil {
		return errors.New("Установите службу TailRemote из этой сборки и запустите настройку снова.")
	}
	defer service.Close()
	config, err := service.Config()
	if err != nil {
		return err
	}
	if !strings.EqualFold(config.BinaryPathName, `"`+path+`" --service`) || !strings.EqualFold(config.ServiceStartName, "LocalSystem") {
		return errors.New("Требуется служба LocalSystem из того же каталога TailRemote.")
	}
	resources, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_AS_DATAFILE_EXCLUSIVE|windows.LOAD_LIBRARY_AS_IMAGE_RESOURCE)
	if err != nil {
		return err
	}
	defer windows.FreeLibrary(resources)
	state, err := service.Query()
	if err != nil {
		return err
	}
	if state.State != svc.Stopped {
		if !confirmAction("Для настройки служба будет остановлена. Все подключения завершатся. Продолжить?") {
			return nil
		}
		if _, err = service.Control(svc.Stop); err != nil {
			return err
		}
		if err = waitService(service, svc.Stopped); err != nil {
			return err
		}
	}
	if err = configureServer(dir, resources); err != nil {
		switch err.Error() {
		case "upgrade_server":
			err = errors.New("Обновите сервер до версии с поддержкой входа по ID.")
		case "invalid_address":
			err = errors.New("Проверьте ссылку из портала и имя компьютера.")
		case "unauthorized":
			err = errors.New("Проверьте срок действия ссылки или текущий PIN.")
		case "rate_limited":
			err = errors.New("Повторите вход через минуту.")
		case "unavailable":
			err = errors.New("Нет связи с сервером. Проверьте сеть и HTTPS.")
		case "access_denied":
			err = errors.New("Доступ не подтверждён. Повторите проверку.")
		case "device_revoked":
			err = errors.New("Регистрация отозвана.")
		}
		return fmt.Errorf("Служба остановлена. %w", err)
	}
	if info, e := book.ServerState(dir); e != nil || !info.Active {
		if !confirmAction("Запустить службу с сохранёнными настройками?") {
			return nil
		}
	}
	if err = service.Start(); err != nil {
		return err
	}
	if err = waitService(service, svc.Running); err != nil {
		return err
	}
	if info, e := book.ServerState(dir); e == nil && info.Active {
		promptBox("Служба запущена. ID компьютера: "+info.PublicID, windows.MB_ICONINFORMATION)
	}
	return nil
}

func waitService(s *mgr.Service, want svc.State) error {
	for i := 0; i < 100; i++ {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State == want {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("Истекло время ожидания службы TailRemote.")
}

func configureServer(dir string, resources windows.Handle) error {
	if m, err := book.MigrationState(dir); err == nil {
		rollback := m.To != "" && confirmAction("Открыть мастер возврата на "+m.From+"? Выберите «Нет», чтобы продолжить настройку режима по ID.")
		if m.Pending || rollback {
			f := form{title: "Перенос с " + m.From + ". После переноса сохранится ваш PIN.", action: "Перенести", fields: [3]string{"Новый сервер", "", "Пароль сервера"}, values: [3]string{m.To, "", ""}}
			if rollback {
				f.title = "Возврат на " + m.From + ". Введите пароль восстановленного сервера."
				f.action = "Вернуть"
				f.fields[0] = ""
			}
			answer, err := f.ask(resources)
			if err != nil {
				return err
			}
			if answer != okButton {
				return errors.New("Изменения отменены.")
			}
			err = book.Transition(dir, f.values[0], f.values[2], rollback, func(current book.Migration) bool { return confirmAction(changePrompt(current, rollback)) })
			f.values = [3]string{}
			if err != nil || rollback {
				return err
			}
		}
	}
	info, err := book.ServerState(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if info.PublicID == "" {
		host, _ := os.Hostname()
		f := form{title: "Вставьте одноразовую ссылку из портала. После добавления назначьте PIN для подключения.", action: "Добавить",
			fields: [3]string{"Ссылка из портала", "Имя компьютера", ""}, values: [3]string{"", host, ""}, canDisable: info.Server != ""}
		answer, e := f.ask(resources)
		if e != nil {
			return e
		}
		if answer == disableButton {
			return disableServer(dir)
		}
		if answer != okButton {
			return errors.New("Регистрация отменена.")
		}
		origin, token, e := invitation(f.values[0])
		if e != nil {
			return e
		}
		if !confirmAction("Зарегистрировать " + f.values[1] + " на сервере " + origin + "?") {
			return errors.New("Регистрация отменена.")
		}
		info, err = book.RegisterServer(dir, origin, f.values[1], token)
		f.values = [3]string{}
		if err != nil {
			return err
		}
	}
	needCurrent := info.PinSet
	for {
		title := info.Server + "\n" + info.Name + " · ID " + info.PublicID
		if info.Active {
			title += "\nУправление включено."
		} else {
			title += "\nУправление выключено."
		}
		if info.PinSet && !info.Active {
			f := form{title: title, action: "Проверить вход", canDisable: true}
			answer, e := f.ask(resources)
			if e != nil {
				return e
			}
			if answer == disableButton {
				return disableServer(dir)
			}
			if answer != okButton {
				return nil
			}
			return book.EnableServer(dir, func(url string) {
				promptBox("В обычном браузере откройте ссылку и подтвердите вход с PIN. Для копирования текста окна нажмите Ctrl+C.\n\n"+url, windows.MB_ICONINFORMATION)
			}, func() bool {
				return confirmAction("Проверка пройдена. Включить удалённое управление по ID на этом компьютере?")
			})
		}
		f := form{title: title, action: "Назначить PIN", fields: [3]string{"", "Новый PIN (6 цифр)", "Повторите PIN"}, pin: true, canDisable: true}
		if needCurrent {
			f.fields[0] = "Текущий PIN"
			f.action = "Сменить PIN"
		}
		answer, e := f.ask(resources)
		if e != nil {
			return e
		}
		if answer == disableButton {
			return disableServer(dir)
		}
		if answer != okButton {
			return nil
		}
		err = book.ServerPIN(dir, f.values[1], f.values[2], f.values[0])
		f.values = [3]string{}
		if err != nil {
			switch err.Error() {
			case "pin_already_set":
				needCurrent = true
				promptBox("На сервере уже назначен PIN. Укажите его перед сменой PIN.", windows.MB_ICONINFORMATION)
				continue
			case "invalid_pin":
				promptBox("Укажите шесть цифр. Проверьте текущий PIN и повтор нового.", windows.MB_ICONWARNING)
				continue
			default:
				return err
			}
		}
		if info.Active {
			return nil
		}
		info.PinSet = true
	}
}
func disableServer(dir string) error {
	if !confirmAction("Отозвать регистрацию и удалить локальный ключ? При следующем запуске будут действовать сохранённые настройки LAN.") {
		return nil
	}
	err := book.DisableServer(dir, false)
	if err != nil && confirmAction("Сервер не подтвердил отзыв. Снять контроль локально и записать событие восстановления? После восстановления связи проверьте отзыв регистрации на сервере.") {
		return book.DisableServer(dir, true)
	}
	return err
}
