package render

import (
	"fmt"
	"time"

	"github.com/kosako/tachograph/internal/schema"
)

// Metric identifiers selectable for display.
const (
	MetricLimit5h     = "limit_5h"     // 5-hour rate-limit % (headroom, or use per limits.display)
	MetricLimitWeekly = "limit_weekly" // weekly rate-limit % (headroom, or use per limits.display)
	MetricContext     = "context"      // context window usage %
	MetricCost        = "cost"         // estimated daily API cost
	MetricTokens      = "tokens"       // daily token count
)

// MenubarMetrics is the subset offered as the menu bar's single metric.
// Context is excluded: it churns per session and isn't a useful at-a-glance
// menu bar figure.
var MenubarMetrics = []string{MetricLimit5h, MetricLimitWeekly, MetricCost, MetricTokens}

// MetricLabel is a short human label for a metric id.
func MetricLabel(metric string) string {
	switch metric {
	case MetricLimit5h:
		return "5h limit"
	case MetricLimitWeekly:
		return "weekly limit"
	case MetricContext:
		return "context"
	case MetricCost:
		return "cost"
	case MetricTokens:
		return "tokens"
	}
	return metric
}

// MetricIsGauge reports whether a metric can drive a 0..1 progress gauge (a
// percentage). cost/tokens are text-only — Metric returns a nil fraction for
// them — so a meter/ring can't represent them and callers fall back to text.
func MetricIsGauge(metric string) bool {
	switch metric {
	case MetricLimit5h, MetricLimitWeekly, MetricContext:
		return true
	}
	return false
}

// ValidMenubarMetric reports whether metric is offered as the menu bar's single
// metric (the MenubarMetrics subset — context is excluded as it churns per
// session and isn't a useful at-a-glance menu bar figure).
func ValidMenubarMetric(metric string) bool {
	for _, m := range MenubarMetrics {
		if m == metric {
			return true
		}
	}
	return false
}

// Metric extracts a metric from a tool: frac is a 0..1 gauge fraction (nil
// when the metric is not a percentage or has no data), text is the compact
// display string ("34%", "$0.05", "989k", or "--"), and pressure classifies
// the underlying used percentage for coloring (PressureOK without one).
// Rate limits fill and read as headroom or use per d while their pressure
// always follows use; context fills and reads as usage.
func Metric(t schema.Tool, metric string, d LimitDisplay) (frac *float64, text string, pressure PressureLevel) {
	if !t.Available || t.Error != nil {
		return nil, Missing, PressureOK
	}
	switch metric {
	case MetricLimit5h:
		return limitMetric(t, schema.WindowFiveHour, d)
	case MetricLimitWeekly:
		return limitMetric(t, schema.WindowWeekly, d)
	case MetricContext:
		if t.Session != nil && t.Session.ContextUsedPct != nil {
			used := *t.Session.ContextUsedPct
			frac, text := pctMetric(used)
			return frac, text, PressureFor(used)
		}
	case MetricCost, MetricTokens:
		if text, ok := todayMetric(t, metric); ok {
			return nil, text, PressureOK
		}
		if text, ok := sessionMetric(t, metric); ok {
			return nil, text, PressureOK
		}
	}
	return nil, Missing, PressureOK
}

// todayMetric is cost or tokens as today's total across all sessions
// (pricing-based), which the "/d" suffix marks it as; ok is false when it is
// unknown. A known total wins even at zero — a day with no usage yet is
// $0.00/d, read the same way as the daily table (DailyCost) — so a session
// cost carried over from an earlier day never shows as today's (#261). Only an
// unknown total (no daily, or, for cost, usage without any priced model) falls
// back to the session's value.
func todayMetric(t schema.Tool, metric string) (text string, ok bool) {
	d := t.Daily
	switch {
	case d == nil:
		return "", false
	case metric == MetricTokens:
		return FormatTokens(d.Tokens) + "/d", true
	case d.CostUSD != nil || d.Tokens == 0:
		return DailyCost(d) + "/d", true
	}
	return "", false
}

// sessionMetric is cost or tokens over the row's session, without the "/d";
// ok is false when the row has none.
func sessionMetric(t schema.Tool, metric string) (text string, ok bool) {
	switch {
	case t.Fallback == nil:
		return "", false
	case metric == MetricTokens && t.Fallback.SessionTokens != nil:
		return FormatTokens(*t.Fallback.SessionTokens), true
	case metric == MetricCost && t.Fallback.EstimatedCostUSD != nil:
		return fmt.Sprintf("$%.2f", *t.Fallback.EstimatedCostUSD), true
	}
	return "", false
}

// ShowsSession reports whether Metric's value is the row's session's, shown
// for want of today's total: such a value is as old as the row (#610).
func ShowsSession(t schema.Tool, metric string) bool {
	if !t.Available || t.Error != nil || metric != MetricCost && metric != MetricTokens {
		return false
	}
	_, today := todayMetric(t, metric)
	_, session := sessionMetric(t, metric)
	return !today && session
}

// MenubarMetric resolves the menu bar's per-tool value. It behaves like
// Metric, except that a limit metric whose window the tool does not report
// falls back to the tool's first reported limit window, prefixed with that
// window's short tag (e.g. "wk17%") so the number style stays unambiguous.
// Rationale: providers add and drop windows server-side — OpenAI temporarily
// removed Codex's 5h window in 2026-07 — and the menu bar should keep showing
// the limit pressure that does exist instead of "--". The fallback self-
// reverts once the configured window reappears in the payload. A shown
// window whose reset time has passed by now reads "--" with no gauge rather
// than falling back to another window: its use belongs to an ended window
// and says nothing about the current one (#374). A metric the menu bar
// doesn't offer (not in MenubarMetrics, context included) reads "--" with no
// gauge, as config's warning for it says (#381).
func MenubarMetric(t schema.Tool, metric string, d LimitDisplay, now time.Time) (frac *float64, text string, pressure PressureLevel) {
	if !ValidMenubarMetric(metric) {
		return nil, Missing, PressureOK
	}
	l, ok := menubarWindow(t, metric)
	if !ok {
		return Metric(t, metric, d)
	}
	if schema.ResetPassed(l, now) {
		return nil, Missing, PressureOK
	}
	frac, text, pressure = limitGauge(*l.UsedPct, d)
	if l.Window != limitWindow(metric) {
		text = windowShort(l.Window) + text
	}
	return frac, text, pressure
}

// MenubarLimit is the window whose value the menu bar shows for a limit
// metric (see MenubarMetric). ok is false for the other metrics, when the
// tool reports no window, and when the shown window's reset time has passed
// by now — the menu bar then shows no value.
func MenubarLimit(t schema.Tool, metric string, now time.Time) (schema.Limit, bool) {
	l, ok := menubarWindow(t, metric)
	if !ok || schema.ResetPassed(l, now) {
		return schema.Limit{}, false
	}
	return l, true
}

// menubarWindow is the window the menu bar shows for a limit metric: the
// configured one when the tool reports it, else the tool's first reported
// window. ok is false for the other metrics and when the tool reports no
// window.
func menubarWindow(t schema.Tool, metric string) (schema.Limit, bool) {
	if !IsLimitMetric(metric) || !t.Available || t.Error != nil {
		return schema.Limit{}, false
	}
	window := limitWindow(metric)
	for _, l := range t.Limits {
		if l.Window == window && l.UsedPct != nil {
			return l, true
		}
	}
	for _, l := range t.Limits {
		if l.UsedPct != nil {
			return l, true
		}
	}
	return schema.Limit{}, false
}

// limitWindow is the window a limit metric reads.
func limitWindow(metric string) string {
	switch metric {
	case MetricLimit5h:
		return schema.WindowFiveHour
	case MetricLimitWeekly:
		return schema.WindowWeekly
	}
	return ""
}

// IsLimitMetric reports whether metric is one of the rate-limit windows.
func IsLimitMetric(metric string) bool {
	return metric == MetricLimit5h || metric == MetricLimitWeekly
}

// windowShort is the compact window name the one-shot CLI and {tool.limits}
// show, and the menu bar when it falls back to a window other than the
// configured one.
func windowShort(window string) string {
	if window == schema.WindowWeekly {
		return "wk"
	}
	return window
}

func limitMetric(t schema.Tool, window string, d LimitDisplay) (*float64, string, PressureLevel) {
	for _, l := range t.Limits {
		if l.Window == window && l.UsedPct != nil {
			return limitGauge(*l.UsedPct, d)
		}
	}
	return nil, Missing, PressureOK
}

// limitGauge is the gauge value of a rate-limit window: fill and text show
// what is left or what is used per d (LimitPct), pressure always reflects
// what is used.
func limitGauge(used float64, d LimitDisplay) (*float64, string, PressureLevel) {
	frac, text := pctMetric(LimitPct(used, d))
	return frac, text, PressureFor(used)
}

func pctMetric(pct float64) (*float64, string) {
	f := pct / 100
	if f < 0 {
		f = 0
	}
	if f > 1 {
		f = 1
	}
	return &f, fmt.Sprintf("%.0f%%", pct)
}
