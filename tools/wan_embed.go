// Package tools embeds the same Wan worker exercised by the standalone handoff test.
package tools

import _ "embed"

//go:embed verify_wan_resume.py
var WanWorker []byte

//go:embed prepare_market_video.py
var PrepareWan []byte
