package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"sort"
)

// A public checkpoint may come from an unknown worker. Check the tensor envelope
// and the exact order/compute bounds before making it available to another worker.
func checkVideoCheckpoint(file, prompt string) error {
	bad := errors.New("视频进度与该订单或内置万相规格不匹配")
	f, e := os.Open(file)
	if e != nil {
		return e
	}
	defer f.Close()
	var size uint64
	if binary.Read(f, binary.LittleEndian, &size) != nil || size < 2 || size > 64<<10 {
		return bad
	}
	b := make([]byte, size)
	if _, e = io.ReadFull(f, b); e != nil {
		return bad
	}
	var header map[string]json.RawMessage
	if json.Unmarshal(b, &header) != nil {
		return bad
	}
	var meta map[string]string
	if json.Unmarshal(header["__metadata__"], &meta) != nil {
		return bad
	}
	delete(header, "__metadata__")
	var state struct {
		Format, Model string
		Runtime       struct{ Upstream, MLX, Format string }
		Steps         int `json:"steps_done"`
		Lower         int `json:"lower_order_nums"`
		Order         int `json:"this_order"`
		Job           struct {
			Prompt                             string
			Width, Height, Frames, Seed, Steps int
			Guidance, Shift                    float64
		}
	}
	if json.Unmarshal([]byte(meta["state"]), &state) != nil {
		return bad
	}
	r := state.Runtime
	if r.Upstream != "796f5b53cab69a3d48a44233ce21aae889e94a08" || r.MLX != "0.32.4" || r.Format != "bf16-dit-unipc-v1" {
		return bad
	}
	j := state.Job
	if state.Format != "mesh-wan-unipc-test-v1" || state.Model != "Wan-AI/Wan2.1-T2V-1.3B" || j.Prompt != prompt || j.Width != 832 || j.Height != 480 || j.Frames != 33 || j.Seed != 73 || j.Steps != 16 || j.Guidance != 5 || j.Shift != 5 || state.Steps < 1 || state.Steps >= 16 || state.Order != min(2, state.Steps) || state.Lower != state.Order {
		return bad
	}
	keys := []string{"positive", "negative", "latent", "last_sample", "time_1", "history_1"}
	if state.Steps > 1 {
		keys = append(keys, "time_0", "history_0")
	}
	if len(header) != len(keys) {
		return bad
	}
	var spans [][2]int64
	for _, k := range keys {
		var t struct {
			Dtype   string
			Shape   []int
			Offsets []int64 `json:"data_offsets"`
		}
		if json.Unmarshal(header[k], &t) != nil || len(t.Offsets) != 2 || t.Shape == nil {
			return bad
		}
		bytesPerValue := int64(4)
		switch k {
		case "positive", "negative":
			if t.Dtype != "BF16" || len(t.Shape) != 2 || t.Shape[0] < 1 || t.Shape[0] > 512 || t.Shape[1] != 4096 {
				return bad
			}
			bytesPerValue = 2
		case "time_0", "time_1":
			if t.Dtype != "I32" || len(t.Shape) != 0 {
				return bad
			}
		default:
			if !slices.Equal(t.Shape, []int{9, 60, 104, 16}) || (t.Dtype != "F32" && t.Dtype != "BF16") {
				return bad
			}
			if t.Dtype == "BF16" {
				bytesPerValue = 2
			}
		}
		n := bytesPerValue
		for _, d := range t.Shape {
			n *= int64(d)
		}
		if t.Offsets[0] < 0 || t.Offsets[1] < 0 || t.Offsets[1] > marketFileLimit || t.Offsets[1]-t.Offsets[0] != n {
			return bad
		}
		spans = append(spans, [2]int64{t.Offsets[0], t.Offsets[1]})
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i][0] < spans[j][0] })
	var end int64
	for _, span := range spans {
		if span[0] != end {
			return bad
		}
		end = span[1]
	}
	st, e := f.Stat()
	if e != nil {
		return e
	}
	if st.Size() != 8+int64(size)+end {
		return bad
	}
	return nil
}
