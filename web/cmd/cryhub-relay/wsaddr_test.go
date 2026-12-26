package main

import "testing"

func TestDeriveWSListenAddr(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"0.0.0.0:9443", "0.0.0.0:9444"},
		{"127.0.0.1:9443", "127.0.0.1:9444"},
		{"127.0.0.1:19443", "127.0.0.1:19444"},
		{"[::]:9443", "[::]:9444"},
		{"127.0.0.1:65535", "127.0.0.1:9444"},
		{"bad-addr", "127.0.0.1:9444"},
	}
	for _, c := range cases {
		if got := deriveWSListenAddr(c.in); got != c.want {
			t.Fatalf("deriveWSListenAddr(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
