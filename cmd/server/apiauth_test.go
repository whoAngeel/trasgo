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
