package main

import (
	"context"
	"strings"

	"golang.org/x/sys/windows/registry"
)

func directorySystemProxy(_ context.Context) string {
	k, e := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if e != nil {
		return ""
	}
	defer k.Close()
	enabled, _, e := k.GetIntegerValue("ProxyEnable")
	if e != nil || enabled == 0 {
		return ""
	}
	servers, _, e := k.GetStringValue("ProxyServer")
	if e != nil {
		return ""
	}
	value := servers
	if strings.Contains(servers, "=") {
		value = ""
		for _, entry := range strings.Split(servers, ";") {
			proto, host, ok := strings.Cut(strings.TrimSpace(entry), "=")
			if ok && strings.EqualFold(proto, "https") {
				value = host
				break
			}
		}
	}
	if value != "" && !strings.Contains(value, "://") {
		value = "http://" + value
	}
	return value
}
