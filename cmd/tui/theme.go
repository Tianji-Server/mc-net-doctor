package main

import (
	"fmt"
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Adaptive warm terracotta & neutral stone palette (dark & light terminals).
// Signature warm terracotta accent + warm neutral stone hierarchy.
var (
	colorAccent = lipgloss.AdaptiveColor{Light: "#C45D3E", Dark: "#D97757"}
	colorPeach  = lipgloss.AdaptiveColor{Light: "#A84A2F", Dark: "#E89B7B"}
	colorText   = lipgloss.AdaptiveColor{Light: "#1F1E1C", Dark: "#ECEAE4"}
	colorSubtle = lipgloss.AdaptiveColor{Light: "#57534E", Dark: "#A8A29E"}
	colorMuted  = lipgloss.AdaptiveColor{Light: "#8C877E", Dark: "#6B6660"}
	colorBorder = lipgloss.AdaptiveColor{Light: "#D6D3CD", Dark: "#3E3B37"}
	colorPillBg = lipgloss.AdaptiveColor{Light: "#EFECE6", Dark: "#262421"}
	colorCodeBg = lipgloss.AdaptiveColor{Light: "#F5F2EC", Dark: "#1E1C1A"}

	colorOK   = lipgloss.AdaptiveColor{Light: "#2E7D4F", Dark: "#73C991"}
	colorWarn = lipgloss.AdaptiveColor{Light: "#B47209", Dark: "#E5A93B"}
	colorErr  = lipgloss.AdaptiveColor{Light: "#C93B46", Dark: "#E06C75"}
	colorInfo = lipgloss.AdaptiveColor{Light: "#3B6FD4", Dark: "#7AA2F7"}
)

var (
	styleBrand = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAccent)

	styleTitle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorText)

	styleSubtle = lipgloss.NewStyle().
			Foreground(colorSubtle)

	styleMuted = lipgloss.NewStyle().
			Foreground(colorMuted)

	styleAccent = lipgloss.NewStyle().
			Foreground(colorAccent).
			Bold(true)

	styleOK = lipgloss.NewStyle().
		Foreground(colorOK).
		Bold(true)

	styleWarn = lipgloss.NewStyle().
			Foreground(colorWarn).
			Bold(true)

	styleErr = lipgloss.NewStyle().
			Foreground(colorErr).
			Bold(true)

	styleInfo = lipgloss.NewStyle().
			Foreground(colorInfo).
			Bold(true)

	stylePill = lipgloss.NewStyle().
			Foreground(colorText).
			Background(colorPillBg).
			Padding(0, 1)

	styleActiveTab = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAccent).
			Border(lipgloss.NormalBorder(), false, false, true, false).
			BorderForeground(colorAccent).
			Padding(0, 1)

	styleInactiveTab = lipgloss.NewStyle().
				Foreground(colorSubtle).
				Border(lipgloss.NormalBorder(), false, false, true, false).
				BorderForeground(colorBorder).
				Padding(0, 1)

	styleCard = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorBorder).
			Padding(0, 1)

	styleFocusCard = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorAccent).
			Padding(0, 1)

	styleCodeBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorBorder).
			Background(colorCodeBg).
			Foreground(colorText).
			Padding(0, 1)

	styleKey = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorPeach)

	styleFooter = lipgloss.NewStyle().
			Foreground(colorSubtle)
)

func renderCard(title, body string, width int, focused bool) string {
	if width < 20 {
		width = 20
	}
	innerW := width - 4 // border (2) + horizontal padding (2)
	if innerW < 10 {
		innerW = 10
	}
	var content string
	if title != "" {
		header := styleAccent.Render("▸ ") + styleTitle.Render(title)
		divider := styleMuted.Render(strings.Repeat("─", innerW))
		content = header + "\n" + divider + "\n" + body
	} else {
		content = body
	}
	st := styleCard
	if focused {
		st = styleFocusCard
	}
	return st.Width(width - 2).Render(content)
}

func renderBadge(level, text string) string {
	var fg lipgloss.AdaptiveColor
	var icon string
	switch level {
	case "ok", "healthy":
		fg = colorOK
		icon = "✓"
	case "warn", "degraded":
		fg = colorWarn
		icon = "▲"
	case "error", "down":
		fg = colorErr
		icon = "✗"
	default:
		fg = colorInfo
		icon = "●"
	}
	return lipgloss.NewStyle().
		Bold(true).
		Foreground(fg).
		Background(colorPillBg).
		Padding(0, 1).
		Render(icon + " " + text)
}

func renderMeter(pct float64, width int, fg lipgloss.AdaptiveColor) string {
	if width < 4 {
		width = 4
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	filled := int(math.Round(pct / 100.0 * float64(width)))
	if filled > width {
		filled = width
	}
	empty := width - filled
	barFilled := lipgloss.NewStyle().Foreground(fg).Render(strings.Repeat("█", filled))
	barEmpty := lipgloss.NewStyle().Foreground(colorBorder).Render(strings.Repeat("░", empty))
	return barFilled + barEmpty
}

func scoreColor(score int) lipgloss.AdaptiveColor {
	switch {
	case score >= 85:
		return colorOK
	case score >= 60:
		return colorWarn
	default:
		return colorErr
	}
}

func latencyColor(ms float64) lipgloss.AdaptiveColor {
	switch {
	case ms <= 0:
		return colorMuted
	case ms < 60:
		return colorOK
	case ms < 130:
		return colorWarn
	default:
		return colorErr
	}
}

var sparkBlocks = []rune{'▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}

// renderSparkline draws a compact Unicode sparkline for positive values.
// Values <= 0 are rendered as a muted gap '·'.
func renderSparkline(vals []float64, maxPoints int, fg lipgloss.AdaptiveColor) string {
	if len(vals) == 0 {
		return styleMuted.Render("(等待采样数据...)")
	}
	if maxPoints > 0 && len(vals) > maxPoints {
		vals = vals[len(vals)-maxPoints:]
	}
	minV := math.MaxFloat64
	maxV := 0.0
	for _, v := range vals {
		if v > 0 {
			if v < minV {
				minV = v
			}
			if v > maxV {
				maxV = v
			}
		}
	}
	if maxV == 0 {
		return styleErr.Render(strings.Repeat("×", len(vals)))
	}
	span := maxV - minV
	if span < 1 {
		span = 1
	}

	okSt := lipgloss.NewStyle().Foreground(fg)
	errSt := lipgloss.NewStyle().Foreground(colorErr)
	var sb strings.Builder
	for _, v := range vals {
		if v <= 0 {
			sb.WriteString(errSt.Render("×"))
			continue
		}
		idx := int(math.Round((v - minV) / span * float64(len(sparkBlocks)-1)))
		if idx < 0 {
			idx = 0
		}
		if idx >= len(sparkBlocks) {
			idx = len(sparkBlocks) - 1
		}
		sb.WriteString(okSt.Render(string(sparkBlocks[idx])))
	}
	return sb.String()
}

func fmtMs(ms float64) string {
	if ms <= 0 {
		return "--"
	}
	return fmt.Sprintf("%.1fms", ms)
}

func dividerLine(width int) string {
	if width < 4 {
		width = 4
	}
	return styleMuted.Render(strings.Repeat("─", width))
}
