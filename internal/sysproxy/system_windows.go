package sysproxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows has no notation for a range, so 172.16.0.0/12 is spelled out.
var localNetworks = []string{"<local>", "localhost", "*.local", "127.*", "[::1]", "10.*", "192.168.*", "169.254.*",
	"172.16.*", "172.17.*", "172.18.*", "172.19.*", "172.20.*", "172.21.*", "172.22.*", "172.23.*",
	"172.24.*", "172.25.*", "172.26.*", "172.27.*", "172.28.*", "172.29.*", "172.30.*", "172.31.*"}

// Names and values from wininet.h.
const (
	internetOptionRefresh             = 37
	internetOptionSettingsChanged     = 39
	internetOptionPerConnectionOption = 75

	internetPerConnFlags         = 1
	internetPerConnProxyServer   = 2
	internetPerConnProxyBypass   = 3
	internetPerConnAutoconfigURL = 4
	internetPerConnFlagsUI       = 10

	proxyTypeDirect = 1
	proxyTypeProxy  = 2
)

var (
	wininet             = windows.NewLazySystemDLL("wininet.dll")
	internetQueryOption = wininet.NewProc("InternetQueryOptionW")
	internetSetOption   = wininet.NewProc("InternetSetOptionW")
	globalFree          = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalFree")
)

// perConnOption matches INTERNET_PER_CONN_OPTIONW on 64-bit Windows only.
type perConnOption struct {
	option uint32
	value  uintptr
}

type perConnOptionList struct {
	size       uint32
	connection *uint16
	count      uint32
	failed     uint32
	options    *perConnOption
}

type windowsProxy struct{}

func Host() System { return windowsProxy{} }

type windowsSettings struct {
	Flags   uint32 `json:"flags"`
	Server  string `json:"server"`
	Bypass  string `json:"bypass"`
	AutoURL string `json:"auto_url"`
}

func (windowsProxy) Read() (json.RawMessage, error) {
	s, err := queryProxy()
	if err != nil {
		return nil, err
	}
	return json.Marshal(s)
}

func (windowsProxy) Use(addr string, bypass []string) error {
	s, err := queryProxy()
	if err != nil {
		return err
	}
	// Leaving out the automatic flags turns those settings off.
	s.Flags = proxyTypeDirect | proxyTypeProxy
	s.Server = addr
	s.Bypass = strings.Join(slices.Concat(localNetworks, bypass), ";")
	return setProxy(s)
}

func (w windowsProxy) Matches(settings json.RawMessage) (bool, error) {
	now, err := w.Read()
	return bytes.Equal(now, settings), err
}

func (windowsProxy) Restore(settings json.RawMessage) error {
	var s windowsSettings
	if err := json.Unmarshal(settings, &s); err != nil {
		return err
	}
	return setProxy(s)
}

func queryProxy() (windowsSettings, error) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		return windowsSettings{}, errors.New("changing the system proxy needs a 64-bit build of rexy")
	}
	options := []perConnOption{
		{option: internetPerConnFlagsUI},
		{option: internetPerConnProxyServer},
		{option: internetPerConnProxyBypass},
		{option: internetPerConnAutoconfigURL},
	}
	list := perConnList(options)
	size := list.size
	ok, _, err := internetQueryOption.Call(0, internetOptionPerConnectionOption, uintptr(unsafe.Pointer(list)), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return windowsSettings{}, fmt.Errorf("read the Windows proxy settings: %w", err)
	}
	return windowsSettings{
		Flags:   uint32(options[0].value),
		Server:  takeString(&options[1]),
		Bypass:  takeString(&options[2]),
		AutoURL: takeString(&options[3]),
	}, nil
}

func setProxy(s windowsSettings) error {
	var pinner runtime.Pinner
	defer pinner.Unpin()
	options := []perConnOption{{option: internetPerConnFlags, value: uintptr(s.Flags)}}
	for _, o := range []struct {
		option uint32
		text   string
	}{
		{internetPerConnProxyServer, s.Server},
		{internetPerConnProxyBypass, s.Bypass},
		{internetPerConnAutoconfigURL, s.AutoURL},
	} {
		text, err := windows.UTF16PtrFromString(o.text)
		if err != nil {
			return err
		}
		pinner.Pin(text)
		options = append(options, perConnOption{option: o.option, value: uintptr(unsafe.Pointer(text))})
	}
	list := perConnList(options)
	if ok, _, err := internetSetOption.Call(0, internetOptionPerConnectionOption, uintptr(unsafe.Pointer(list)), uintptr(list.size)); ok == 0 {
		return fmt.Errorf("change the Windows proxy settings: %w", err)
	}
	// Running programs reread the settings only after both of these.
	for _, option := range []uintptr{internetOptionSettingsChanged, internetOptionRefresh} {
		if ok, _, err := internetSetOption.Call(0, option, 0, 0); ok == 0 {
			return fmt.Errorf("announce the Windows proxy settings: %w", err)
		}
	}
	return nil
}

func perConnList(options []perConnOption) *perConnOptionList {
	return &perConnOptionList{
		size:    uint32(unsafe.Sizeof(perConnOptionList{})),
		count:   uint32(len(options)),
		options: &options[0],
	}
}

// takeString copies a string that WinINet allocated, then frees it.
func takeString(o *perConnOption) string {
	if o.value == 0 {
		return ""
	}
	s := windows.UTF16PtrToString(*(**uint16)(unsafe.Pointer(&o.value)))
	globalFree.Call(o.value)
	return s
}
