package pool

import (
	"strings"
	"testing"
)

func TestReadList(t *testing.T) {
	list, err := ReadList(strings.NewReader("\ufeff# free proxies\n"+
		"8.8.8.8:80\r\n"+
		"8.8.8.8:80\n"+
		"8.8.4.4:3128:ann:p:w\n"+
		"SOCKS5h://bob:p%40ss@1.1.1.1:1080/\n"+
		"eve:p%40ss@1.0.0.1:81\n"+
		"[2606:4700::1111]:8080\n"+
		"\n"+
		"socks4://9.9.9.9:1080\nhttps://9.9.9.9:443\n"+
		"example.com:80\n9.9.9.9:0\n9.9.9.9\n<html>\n"+
		"127.0.0.1:80\n192.168.1.1:80\n169.254.169.254:80\n100.64.0.1:80\n[::ffff:10.0.0.1]:80\n0.0.0.0:80\n"),
		ListOptions{Protocol: "http"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"http 8.8.8.8:80  ",
		"http 8.8.4.4:3128 ann p:w",
		"socks5 1.1.1.1:1080 bob p@ss",
		"http 1.0.0.1:81 eve p%40ss",
		"http [2606:4700::1111]:8080  ",
	}
	var got []string
	for _, e := range list.Endpoints {
		got = append(got, strings.Join([]string{e.Protocol, e.Addr, e.Account, e.Password}, " "))
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("endpoints:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if list.Unsupported != 2 || list.Invalid != 4 || list.Private != 6 {
		t.Errorf("skipped %d unsupported, %d invalid, %d private; want 2, 4, 6", list.Unsupported, list.Invalid, list.Private)
	}
}
