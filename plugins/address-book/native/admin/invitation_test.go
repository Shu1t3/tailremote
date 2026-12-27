package main

import (
	"strings"
	"testing"
)

func TestInvitation(t *testing.T) {
	token := "tr1_" + strings.Repeat("x", 43)
	link := "https://book.example.org:8443/#enroll=" + token
	server, secret, err := invitation(link)
	if err != nil || server != "https://book.example.org:8443" || secret != token {
		t.Fatal("valid invitation refused")
	}
	for _, bad := range []string{"", link + "x", link[:len(link)-1], strings.Replace(link, "https", "http", 1), strings.Replace(link, "book.", "user@book.", 1), strings.Replace(link, "/#", "/path/#", 1), strings.Replace(link, "/#", "/?", 1)} {
		if _, _, err := invitation(bad); err == nil {
			t.Error("accepted invalid invitation")
		}
	}
}
