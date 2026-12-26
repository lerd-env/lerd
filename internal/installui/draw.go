package installui

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"

	"charm.land/lipgloss/v2"
)

type rgb struct{ r, g, b float64 }

// The logo's own colours, the same on any background.
var (
	brand = rgb{239, 51, 31} // front
	shade = rgb{209, 83, 71} // side
	ember = rgb{120, 24, 16} // windows
	glow  = rgb{255, 225, 218}
)

// The colours that have to stand out from the terminal's background.
var pink, unlit, track, muted, bright, green, gold rgb

func init() { setBackground(true) }

func setBackground(dark bool) {
	if dark {
		pink, unlit, track = rgb{255, 131, 121}, rgb{74, 34, 31}, rgb{75, 62, 64}
		muted, bright = rgb{138, 128, 130}, rgb{240, 232, 232}
		green, gold = rgb{74, 222, 128}, rgb{250, 204, 21}
		return
	}
	pink, unlit, track = rgb{196, 38, 22}, rgb{246, 214, 208}, rgb{206, 194, 194}
	muted, bright = rgb{104, 94, 96}, rgb{32, 24, 26}
	green, gold = rgb{21, 128, 61}, rgb{161, 98, 7}
}

func clamp(v float64) float64 { return max(0, min(1, v)) }

func mix(a, b rgb, t float64) rgb {
	t = clamp(t)
	return rgb{a.r + (b.r-a.r)*t, a.g + (b.g-a.g)*t, a.b + (b.b-a.b)*t}
}

func fg(c rgb, s string) string {
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[39m", int(c.r), int(c.g), int(c.b), s)
}

func bold(s string) string { return "\x1b[1m" + s + "\x1b[22m" }

func pad(s string, w int) string {
	if n := w - lipgloss.Width(s); n > 0 {
		return s + strings.Repeat(" ", n)
	}
	return s
}

func spin(t float64) string {
	f := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	return string(f[int(t*12)%len(f)])
}

// beam is the progress bar, with a light running along the filled part.
func beam(w int, frac, t float64) string {
	var b strings.Builder
	fill := frac * float64(w)
	head := math.Mod(t*28, float64(w)+24) - 8
	for i := range w {
		x := float64(i)
		if x >= fill {
			b.WriteString(fg(track, "─"))
			continue
		}
		c := mix(ember, brand, x/float64(w)*1.6)
		c = mix(c, pink, (x-fill+7)/7)
		c = mix(c, glow, .8*math.Exp(-math.Pow((x-head)/3, 2)))
		b.WriteString(fg(c, "━"))
	}
	return b.String()
}

// logoPNG is docs/public/assets/logo.svg cropped to the drawing.
//
//go:embed logo.png
var logoPNG []byte

const logoRatio = 40.0 / 45.0

type cell struct{ front, side, window float64 }

var (
	logo   image.Image
	traced = map[[2]int][]cell{}
)

// trace samples the logo once per size; every frame after that reuses it.
func trace(w, rows int) []cell {
	key := [2]int{w, rows}
	if c, ok := traced[key]; ok {
		return c
	}
	if logo == nil {
		im, err := png.Decode(bytes.NewReader(logoPNG))
		if err != nil {
			panic("installui: the embedded logo is broken: " + err.Error())
		}
		logo = im
	}
	b := logo.Bounds()
	cw, ch := float64(b.Dx())/float64(w), float64(b.Dy())/float64(rows)
	cells := make([]cell, w*rows)
	for n := range cells {
		x, y := float64(n%w), float64(n/w)
		for s := range 64 {
			px := int((x + (float64(s%8)+.5)/8) * cw)
			py := int((y + (float64(s/8)+.5)/8) * ch)
			c := color.NRGBAModel.Convert(logo.At(px, py)).(color.NRGBA)
			switch {
			case c.A < 30:
			case c.A < 128:
				cells[n].window++
			case c.G > 70:
				cells[n].side++
			default:
				cells[n].front++
			}
		}
	}
	traced[key] = cells
	return cells
}

// logoSize is the largest logo that fits in w by rows.
func logoSize(w, rows int) (int, int) {
	rows = min(rows, int(float64(w)/2/logoRatio))
	return int(float64(rows) * 2 * logoRatio), rows
}

// look is what the logo shows at one moment.
type look struct {
	built float64 // seconds since its construction began
	frac  float64 // install progress, lights it from the bottom
	power float64 // 1 lights all of it whatever the progress, 0 follows frac
	shine float64 // seconds since the finishing glint began, negative for none
}

const (
	fallTime  = .4 // one character's way down
	buildTime = 2.2
)

// asciiLogo draws the Lerd logo in plain characters.
func asciiLogo(w, rows int, k look) []string {
	cells := trace(w, rows)
	chars := make([]string, w*rows)
	for n, c := range cells {
		if (c.front+c.side+c.window)/64 < .62 {
			continue
		}
		x, y := n%w, n/w
		fx, fy := (float64(x)+.5)/float64(w), (float64(y)+.5)/float64(rows)
		char, full := "@", brand
		switch {
		case c.window > 26:
			char, full = ":", ember
		case c.side > c.front:
			char, full = "*", shade
		}
		lit, col := 1-fy <= k.frac, full
		if !lit {
			col = mix(mix(unlit, full, .4), full, k.power)
		}
		if k.shine >= 0 {
			d := (fx + fy*.5 - (k.shine*1.5 - .3)) / .13
			col = mix(col, glow, .8*math.Exp(-d*d))
		}
		// Rows land from the bottom up, each character a little out of step.
		since := k.built - (1-fy)*(buildTime-fallTime-.5) - .25*noise(n)
		if since < 0 {
			continue
		}
		if since < fallTime {
			left := 1 - since/fallTime
			if y -= int(left * left * 9); y < 0 || chars[y*w+x] != "" {
				continue
			}
			col = mix(ember, pink, since/fallTime)
		} else {
			col = mix(glow, col, (since-fallTime)/.35)
		}
		s := fg(col, char)
		if lit || k.power > .5 {
			s = bold(s)
		}
		chars[y*w+x] = s
	}
	out := make([]string, rows)
	for y := range rows {
		var l strings.Builder
		for _, c := range chars[y*w : (y+1)*w] {
			if c == "" {
				c = " "
			}
			l.WriteString(c)
		}
		out[y] = l.String()
	}
	return out
}

func noise(n int) float64 {
	_, f := math.Modf(math.Abs(math.Sin(float64(n)*12.9898+4.1) * 43758.5453))
	return f
}
