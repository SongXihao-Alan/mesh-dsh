package main

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// The legacy persona event still carries the display name in Text. Older peers can
// consume it and keep syncing. Updated peers also project the explicitly edited part.
type agentProfile struct {
	Style, Character, Work string
}

func (p agentProfile) styleInstruction() string {
	switch p.Style {
	case "warm":
		return "温和耐心，先理解用户的处境，表达自然。"
	case "direct":
		return "坦率直接，先给结论，省去客套。"
	case "precise":
		return "严谨审慎，明确区分事实、推断和不确定之处。"
	default:
		return "自然平衡，清楚、友善地回应用户。"
	}
}
func (p agentProfile) validate() error {
	switch p.Style {
	case "", "balanced", "warm", "direct", "precise":
	default:
		return errors.New("未知的表达风格")
	}
	if utf8.RuneCountInString(p.Character) > 800 || utf8.RuneCountInString(p.Work) > 1800 {
		return errors.New("性格说明最多 800 字，工作偏好最多 1800 字")
	}
	return nil
}
func (p agentProfile) writeContext(b *strings.Builder) {
	fmt.Fprintln(b, "表达风格："+p.styleInstruction())
	if p.Character != "" {
		fmt.Fprintln(b, "性格说明："+p.Character)
	}
	if p.Work != "" {
		fmt.Fprintln(b, "工作偏好："+p.Work)
	}
	fmt.Fprintln(b, "用户本轮明确要求优先于上述默认偏好。")
}
func (a *app) saveProfile(part, name string, p agentProfile) (event, error) {
	if part != "character" && part != "work" && part != "all" {
		return event{}, errors.New("请选择要保存的档案部分")
	}
	if err := p.validate(); err != nil {
		return event{}, err
	}
	v := event{Kind: "persona", Text: strings.TrimSpace(name), ProfilePart: part}
	if part == "character" || part == "all" {
		v.Style = p.Style
		if v.Style == "" {
			v.Style = "balanced"
		}
		v.Character = strings.TrimSpace(p.Character)
	}
	if part == "work" || part == "all" {
		v.Work = strings.TrimSpace(p.Work)
	}
	if part == "work" {
		v.Text = a.journal.view().Name
	}
	return a.record(v)
}
