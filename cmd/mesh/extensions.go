package main

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type extension struct {
	Name     string
	Kind     string
	Enabled  bool
	Content  string `json:",omitempty"`
	Endpoint string `json:",omitempty"`
}

var extensionName = regexp.MustCompile("^[a-z][a-z0-9-]{0,47}$")

func (x extension) validate() error {
	if !extensionName.MatchString(x.Name) {
		return errors.New("扩展名称由小写字母、数字和短横线组成，以字母开头")
	}
	switch x.Kind {
	case "skill":
		if len(x.Content) > 64<<10 || !strings.HasPrefix(strings.ReplaceAll(x.Content, "\r\n", "\n"), "---\n") {
			return errors.New("请选择含 name、description 的 SKILL.md")
		}
		front, _, ok := strings.Cut(strings.ReplaceAll(x.Content, "\r\n", "\n")[4:], "\n---")
		named, described := false, false
		for _, line := range strings.Split(front, "\n") {
			key, v, found := strings.Cut(line, ":")
			if !found {
				continue
			}
			v = strings.Trim(strings.TrimSpace(v), "'\"")
			if key == "name" {
				named = v == x.Name
			}
			if key == "description" {
				described = v != ""
			}
		}
		if !ok || !named || !described {
			return errors.New("SKILL.md 需要有效的名称与说明")
		}
	case "mcp":
		u, e := url.Parse(x.Endpoint)
		if e != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "::1") {
			return errors.New("请填写本机 MCP 服务的 HTTP 地址")
		}
	default:
		return errors.New("不支持的扩展类型")
	}
	return nil
}
func (a *app) editExtension(op string, x extension) error {
	return a.change(func(c *config) error {
		i := slices.IndexFunc(c.Extensions, func(v extension) bool { return v.Kind == x.Kind && v.Name == x.Name })
		if op == "extension-save" {
			if err := x.validate(); err != nil {
				return err
			}
			x.Enabled = true
			if i >= 0 {
				c.Extensions[i] = x
				return nil
			}
			if len(c.Extensions) >= 12 {
				return errors.New("每台设备可登记 12 个扩展")
			}
			c.Extensions = append(c.Extensions, x)
			return nil
		}
		if i < 0 {
			return errors.New("未找到扩展")
		}
		if op == "extension-remove" {
			c.Extensions = slices.Delete(c.Extensions, i, i+1)
		} else {
			c.Extensions[i].Enabled = x.Enabled
		}
		return nil
	})
}
func prepareExtensions(home string, extensions []extension) ([]object, error) {
	var plugins []object
	skills := false
	for _, x := range extensions {
		if !x.Enabled {
			continue
		}
		if err := x.validate(); err != nil {
			return nil, err
		}
		if x.Kind == "mcp" {
			plugins = append(plugins, object{"id": "local-mcp-" + x.Name, "name": "@deepseek-ai/dsh-mcp-client", "config": object{"transport": "streamable-http", "serverName": "local_" + x.Name, "url": x.Endpoint, "startupTimeoutMs": 8000, "reconnect": object{"enabled": false}}})
			continue
		}
		dir := filepath.Join(home, "skills", x.Name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(x.Content), 0600); err != nil {
			return nil, err
		}
		skills = true
	}
	if skills {
		plugins = append(plugins, object{"id": "mesh-skill-registry", "name": "@deepseek-ai/dsh-skill"}, object{"id": "mesh-skill-files", "name": "@deepseek-ai/dsh-skill-filesystem", "config": object{"includeDefaultRoots": false, "customSkillDirs": []string{filepath.Join(home, "skills")}, "watch": false}}, object{"id": "mesh-skill-tool", "name": "@deepseek-ai/dsh-tool-skill"})
	}
	return plugins, nil
}
