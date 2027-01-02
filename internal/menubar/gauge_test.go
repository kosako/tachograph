package menubar

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image/png"
	"math"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/render"
	"github.com/kosako/tachograph/internal/schema"
)

func toolWith(name string, pct5 float64) schema.Tool {
	m5 := 300
	return schema.Tool{
		Tool:      name,
		Available: true,
		Backend:   schema.BackendSubscription,
		Limits:    []schema.Limit{{Window: "5h", WindowMinutes: &m5, UsedPct: &pct5}},
	}
}

// decode returns the image's size in pixels.
func decode(t *testing.T, b64 string) (w, h int) {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	return b.Dx(), b.Dy()
}

// resolution returns the pixels per inch the image says it has, across and
// down: what its pHYs chunk, which has to come before the pixels, tells.
func resolution(t *testing.T, b64 string) (x, y float64) {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	for rest := raw[8:]; len(rest) >= 12; {
		n, kind := binary.BigEndian.Uint32(rest), string(rest[4:8])
		data := rest[8 : 8+n]
		if kind == "IDAT" {
			break
		}
		if kind == "pHYs" {
			if n != 9 || data[8] != 1 {
				t.Fatalf("pHYs = % x, want pixels per meter", data)
			}
			perInch := func(b []byte) float64 { return float64(binary.BigEndian.Uint32(b)) * 0.0254 }
			return perInch(data), perInch(data[4:])
		}
		rest = rest[12+n:]
	}
	t.Fatal("no pHYs chunk before the pixels")
	return 0, 0
}

// The image has two pixels for each point it is shown at, and says so: shown at
// 72 points to the inch, a tool is 22 points high and two are 46 wide, as when
// it had one (#627).
func TestPNGBase64Resolution(t *testing.T) {
	for n, points := range map[int]int{1: 22, 2: 46} {
		tools := []schema.Tool{toolWith(schema.ToolClaudeCode, 34), toolWith(schema.ToolCodex, 78)}[:n]
		b64, ok := PNGBase64(schema.Status{Tools: tools}, time.Now(), true, render.MetricLimit5h, render.LimitRemaining)
		if !ok {
			t.Fatal("PNGBase64 not ok")
		}
		w, h := decode(t, b64)
		if w != 2*points || h != 44 {
			t.Errorf("%d tools: %dx%d pixels, want %dx44", n, w, h, 2*points)
		}
		x, y := resolution(t, b64)
		if gotW, gotH := float64(w)*72/x, float64(h)*72/y; math.Abs(gotW-float64(points)) > 0.01 || math.Abs(gotH-22) > 0.01 {
			t.Errorf("%d tools: shown at %.3fx%.3f points, want %dx22", n, gotW, gotH, points)
		}
	}
}

func TestPNGBase64Empty(t *testing.T) {
	if _, ok := PNGBase64(schema.Status{}, time.Now(), true, render.MetricLimit5h, render.LimitRemaining); ok {
		t.Error("PNGBase64 should be !ok with no tools")
	}
}

// The fill must track 5h headroom: the ring drains as the window is used, so
// a lightly used gauge has strictly more ink than a heavily used one (#223).
func TestFillScalesWithHeadroom(t *testing.T) {
	ink := func(pct float64) int {
		b64, ok := PNGBase64(schema.Status{Tools: []schema.Tool{toolWith(schema.ToolClaudeCode, pct)}}, time.Now(), true, render.MetricLimit5h, render.LimitRemaining)
		if !ok {
			t.Fatal("not ok")
		}
		raw, _ := base64.StdEncoding.DecodeString(b64)
		img, _ := png.Decode(bytes.NewReader(raw))
		var sum int
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				_, _, _, a := img.At(x, y).RGBA()
				sum += int(a >> 8)
			}
		}
		return sum
	}
	light, heavy := ink(10), ink(90)
	if light <= heavy {
		t.Errorf("expected more ink at 10%% used (%d) than 90%% used (%d)", light, heavy)
	}
}

// With the used display the ring fills as the window is used (#228): a
// heavily used gauge has strictly more ink than a lightly used one, an
// exhausted window is a full red ring, and an untouched window draws the
// same neutral track as a tool without limit data (no exhausted-track
// painting, which only makes sense for a drained headroom arc).
func TestFillScalesWithUse(t *testing.T) {
	encode := func(tools []schema.Tool) []byte {
		b64, ok := PNGBase64(schema.Status{Tools: tools}, time.Now(), true, render.MetricLimit5h, render.LimitUsed)
		if !ok {
			t.Fatal("not ok")
		}
		raw, _ := base64.StdEncoding.DecodeString(b64)
		return raw
	}
	ink := func(pct float64) int {
		img, _ := png.Decode(bytes.NewReader(encode([]schema.Tool{toolWith(schema.ToolClaudeCode, pct)})))
		var sum int
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				_, _, _, a := img.At(x, y).RGBA()
				sum += int(a >> 8)
			}
		}
		return sum
	}
	if light, heavy := ink(10), ink(90); heavy <= light {
		t.Errorf("used display: expected more ink at 90%% used (%d) than 10%% used (%d)", heavy, light)
	}
	if n := reddishFor(t, schema.Status{Tools: []schema.Tool{toolWith(schema.ToolClaudeCode, 100)}}, true, render.LimitUsed); n == 0 {
		t.Error("used display: 100% used ring has no red pixels")
	}
	noLimits := schema.Tool{Tool: schema.ToolClaudeCode, Available: true, Backend: schema.BackendSubscription}
	if !bytes.Equal(encode([]schema.Tool{toolWith(schema.ToolClaudeCode, 0)}), encode([]schema.Tool{noLimits})) {
		t.Error("used display: 0% used ring differs from the no-limit ring (track must stay neutral)")
	}
}

// reddish counts pixels whose color reads as the danger red on either
// appearance (logo and neutral tracks are white/near-black, so they never
// qualify).
func reddish(t *testing.T, s schema.Status, dark bool) int {
	t.Helper()
	return reddishFor(t, s, dark, render.LimitRemaining)
}

func reddishFor(t *testing.T, s schema.Status, dark bool, d render.LimitDisplay) int {
	t.Helper()
	b64, ok := PNGBase64(s, time.Now(), dark, render.MetricLimit5h, d)
	if !ok {
		t.Fatal("not ok")
	}
	raw, _ := base64.StdEncoding.DecodeString(b64)
	img, _ := png.Decode(bytes.NewReader(raw))
	var n int
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			if a > 0 && r > g+g/2 && r > bl+bl/2 {
				n++
			}
		}
	}
	return n
}

// A window with (almost) nothing left draws no visible headroom arc — none at
// 100% used, a sub-sample sliver at 99.9% — which must not collapse into the
// same picture as a tool without limit data: the ring keeps its danger color
// on the track (#223 review R1/R3).
func TestExhaustedRingStaysVisible(t *testing.T) {
	noLimits := schema.Tool{Tool: schema.ToolClaudeCode, Available: true, Backend: schema.BackendSubscription}
	for _, dark := range []bool{true, false} {
		for _, used := range []float64{97, 99, 99.9, 100} {
			if n := reddish(t, schema.Status{Tools: []schema.Tool{toolWith(schema.ToolClaudeCode, used)}}, dark); n == 0 {
				t.Errorf("dark=%v: %v%% used ring has no red pixels; near-exhaustion is invisible", dark, used)
			}
		}
		if missing := reddish(t, schema.Status{Tools: []schema.Tool{noLimits}}, dark); missing != 0 {
			t.Errorf("dark=%v: no-limit ring has %d red pixels, want 0 (neutral track)", dark, missing)
		}
	}
}

// The ring goes over to the pressure color once its arc is shorter than a point
// on the screen, however many pixels of the image that is: the ring is about 61
// points long, so a point is some 1.6% of the window.
func TestExhaustedRingFromOnePoint(t *testing.T) {
	red := func(used float64) int {
		return reddish(t, schema.Status{Tools: []schema.Tool{toolWith(schema.ToolClaudeCode, used)}}, true)
	}
	full := red(100)
	if n := red(98.6); n < full*9/10 { // 0.85 points, 1.7 pixels
		t.Errorf("98.6%% used: %d red pixels, want the whole ring (%d)", n, full)
	}
	if n := red(98.1); n == 0 || n > full/5 { // 1.15 points
		t.Errorf("98.1%% used: %d red pixels, want just the arc (the whole ring has %d)", n, full)
	}
}

// A tool reporting only a weekly window must still fill the ring when the
// menu bar metric is limit_5h — the ring falls back to the available window
// (Codex dropped its 5h window in 2026-07, issue #210).
func TestFallbackFillsRingFromAvailableWindow(t *testing.T) {
	ink := func(pctW float64) int {
		mW := 10080
		weeklyOnly := schema.Tool{
			Tool:      schema.ToolCodex,
			Available: true,
			Backend:   schema.BackendSubscription,
			Limits:    []schema.Limit{{Window: "weekly", WindowMinutes: &mW, UsedPct: &pctW}},
		}
		b64, ok := PNGBase64(schema.Status{Tools: []schema.Tool{weeklyOnly}}, time.Now(), true, render.MetricLimit5h, render.LimitRemaining)
		if !ok {
			t.Fatal("not ok")
		}
		raw, _ := base64.StdEncoding.DecodeString(b64)
		img, _ := png.Decode(bytes.NewReader(raw))
		var sum int
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				_, _, _, a := img.At(x, y).RGBA()
				sum += int(a >> 8)
			}
		}
		return sum
	}
	light, heavy := ink(10), ink(90)
	if light <= heavy {
		t.Errorf("expected the weekly fallback to drive the ring: ink at 10%% used (%d) should exceed 90%% used (%d)", light, heavy)
	}
}

func TestUnavailableRendersTrackOnly(t *testing.T) {
	// An unavailable tool still produces a gauge (dim track + dim logo),
	// so the image dimensions stay stable.
	s := schema.Status{Tools: []schema.Tool{schema.Unavailable(schema.ToolCodex)}}
	b64, ok := PNGBase64(s, time.Now(), true, render.MetricLimit5h, render.LimitRemaining)
	if !ok {
		t.Fatal("not ok")
	}
	if w, h := decode(t, b64); w != 44 || h != 44 {
		t.Errorf("dims = %dx%d, want 44x44", w, h)
	}
}

// A ring whose window's reset time has passed draws no value — the same
// image as a tool without limits — rather than the ended cycle's (#374).
func TestPNGResetPassedWindowDrawsNoValue(t *testing.T) {
	now := time.Date(2026, 6, 13, 5, 0, 0, 0, time.UTC)
	passed := now.Add(-time.Minute).Format(time.RFC3339)
	ended := toolWith(schema.ToolClaudeCode, 95)
	ended.Limits[0].ResetsAt = &passed
	none := toolWith(schema.ToolClaudeCode, 95)
	none.Limits = nil
	draw := func(tl schema.Tool, at time.Time) string {
		b64, ok := PNGBase64(schema.Status{Tools: []schema.Tool{tl}}, at, true, render.MetricLimit5h, render.LimitRemaining)
		if !ok {
			t.Fatal("PNGBase64 rendered nothing")
		}
		return b64
	}
	if draw(ended, now) != draw(none, now) {
		t.Error("a window past its reset drew a value")
	}
	if draw(ended, now.Add(-2*time.Minute)) == draw(none, now) {
		t.Error("a window before its reset drew no value")
	}
}
