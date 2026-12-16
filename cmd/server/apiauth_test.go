package main

import (
	"strings"
	"testing"
)

const validAPIToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func envOf(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestLoadAPIAuth(t *testing.T) {
	tests := []struct {
		name     string
		env      map[string]string
		addr     string
		want     apiAuthSettings
		errMatch string
	}{
		{name: "token", env: map[string]string{envAPIToken: validAPIToken}, addr: httpAddr, want: apiAuthSettings{Token: validAPIToken}},
		{name: "nothing configured", env: nil, addr: httpAddr, errMatch: "not configured"},
		{name: "insecure false without token", env: map[string]string{envAPIInsecure: "false"}, addr: httpAddr, errMatch: "not configured"},
		{name: "token and insecure", env: map[string]string{envAPIToken: validAPIToken, envAPIInsecure: "true"}, addr: httpAddr, errMatch: "contradictory"},
		{name: "short token", env: map[string]string{envAPIToken: "secret"}, addr: httpAddr, errMatch: "at least 64"},
		{name: "token with space", env: map[string]string{envAPIToken: validAPIToken[:40] + " " + validAPIToken[41:]}, addr: httpAddr, errMatch: "whitespace"},
		{name: "invalid flag", env: map[string]string{envAPIInsecure: "yes"}, addr: httpAddr, errMatch: "true or false"},
		{name: "insecure on 127.0.0.1", env: map[string]string{envAPIInsecure: "true"}, addr: "127.0.0.1:3051", want: apiAuthSettings{Insecure: true}},
		{name: "insecure on localhost", env: map[string]string{envAPIInsecure: "true"}, addr: "localhost:3051", want: apiAuthSettings{Insecure: true}},
		{name: "insecure on ::1", env: map[string]string{envAPIInsecure: "true"}, addr: "[::1]:3051", want: apiAuthSettings{Insecure: true}},
		{name: "insecure on all interfaces", env: map[string]string{envAPIInsecure: "true"}, addr: "0.0.0.0:3051", errMatch: "loopback"},
		{name: "insecure on LAN", env: map[string]string{envAPIInsecure: "true"}, addr: "192.168.1.10:3051", errMatch: "loopback"},
		{name: "insecure on hostname", env: map[string]string{envAPIInsecure: "true"}, addr: "coordinator.lan:3051", errMatch: "loopback"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadAPIAuth(envOf(tt.env), tt.addr)
			if tt.errMatch != "" {
				if err == nil || !strings.Contains(err.Error(), tt.errMatch) {
					t.Fatalf("loadAPIAuth() error = %v, want containing %q", err, tt.errMatch)
				}
				if err != nil && strings.Contains(err.Error(), validAPIToken[:16]) {
					t.Fatalf("error leaks the token: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("loadAPIAuth() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("loadAPIAuth() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestLoadHTTPAddr(t *testing.T) {
	tests := []struct {
		name     string
		value    string
		want     string
		errMatch string
	}{
		{name: "unset keeps loopback default", value: "", want: "127.0.0.1:3051"},
		{name: "all interfaces", value: "0.0.0.0:3051", want: "0.0.0.0:3051"},
		{name: "ipv6 loopback", value: "[::1]:8080", want: "[::1]:8080"},
		{name: "hostname", value: "coordinator:3051", want: "coordinator:3051"},
		{name: "missing port", value: "0.0.0.0", errMatch: envHTTPAddr},
		{name: "empty port", value: "0.0.0.0:", errMatch: "port"},
		{name: "non numeric port", value: "0.0.0.0:http", errMatch: "port"},
		{name: "port zero", value: "0.0.0.0:0", errMatch: "port"},
		{name: "port out of range", value: "0.0.0.0:70000", errMatch: "port"},
		{name: "surrounding space", value: " 0.0.0.0:3051", errMatch: envHTTPAddr},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadHTTPAddr(envOf(map[string]string{envHTTPAddr: tt.value}))
			if tt.errMatch != "" {
				if err == nil || !strings.Contains(err.Error(), tt.errMatch) {
					t.Fatalf("loadHTTPAddr(%q) error = %v, want containing %q", tt.value, err, tt.errMatch)
				}
				return
			}
			if err != nil {
				t.Fatalf("loadHTTPAddr(%q) error = %v", tt.value, err)
			}
			if got != tt.want {
				t.Fatalf("loadHTTPAddr(%q) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}

func TestInsecureRejectedOnConfiguredNonLoopbackAddr(t *testing.T) {
	getenv := envOf(map[string]string{envHTTPAddr: "0.0.0.0:3051", envAPIInsecure: "true"})
	addr, err := loadHTTPAddr(getenv)
	if err != nil {
		t.Fatalf("loadHTTPAddr() error = %v", err)
	}
	if _, err := loadAPIAuth(getenv, addr); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("loadAPIAuth() error = %v, want loopback rejection", err)
	}
}
