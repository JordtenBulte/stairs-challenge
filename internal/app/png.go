package app

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"stairs-challenge/internal/fun"
	"stairs-challenge/internal/store"
)

// leaderboardPNG renders the leaderboard as an image for email and link previews.
func (a *App) leaderboardPNG(w http.ResponseWriter, r *http.Request) {
	if !a.unlocked(w, r) {
		http.Error(w, "Access code required", http.StatusUnauthorized)
		return
	}
	now := time.Now().In(a.cfg.Location)
	sel := a.requestedPeriod(r, now)
	standings, err := a.db.LeaderboardBetween(r.Context(), sel.From, sel.To)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	height, err := a.db.Height(r.Context())
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	img, err := drawLeaderboard(standings, height, sel, now)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		a.serverError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=60")
	if r.URL.Query().Get("download") == "1" {
		name := "stairs-leaderboard-" + now.Format("2006-01-02")
		if sel.Week() {
			name = "stairs-leaderboard-week-" + sel.Key
		}
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.png"`)
	}
	buf.WriteTo(w)
}

var (
	colBgTop    = color.RGBA{11, 18, 36, 255}
	colBgBottom = color.RGBA{30, 41, 72, 255}
	colCard     = color.RGBA{255, 255, 255, 14}
	colTrack    = color.RGBA{255, 255, 255, 22}
	colText     = color.RGBA{241, 245, 249, 255}
	colMuted    = color.RGBA{148, 163, 184, 255}
	colAccent   = color.RGBA{251, 146, 60, 255}
	colGold     = color.RGBA{250, 204, 21, 255}
	colSilver   = color.RGBA{203, 213, 225, 255}
	colBronze   = color.RGBA{217, 119, 6, 255}
	colRankText = color.RGBA{15, 23, 42, 255}
)

type faces struct{ title, sub, name, rank, num, small font.Face }

var (
	facesOnce sync.Once
	fc        faces
	facesErr  error
)

func loadFaces() (faces, error) {
	facesOnce.Do(func() {
		bold, err := opentype.Parse(gobold.TTF)
		if err != nil {
			facesErr = err
			return
		}
		reg, err := opentype.Parse(goregular.TTF)
		if err != nil {
			facesErr = err
			return
		}
		face := func(f *opentype.Font, size float64) font.Face {
			if facesErr != nil {
				return nil
			}
			ff, err := opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
			if err != nil {
				facesErr = err
			}
			return ff
		}
		fc = faces{
			title: face(bold, 54),
			sub:   face(reg, 26),
			name:  face(bold, 28),
			rank:  face(bold, 24),
			num:   face(bold, 32),
			small: face(reg, 20),
		}
	})
	return fc, facesErr
}

const (
	imgW    = 1200
	pad     = 64
	headerH = 260
	rowH    = 68
	footerH = 90
)

func drawLeaderboard(standings []store.Standing, height fun.Height, sel period, now time.Time) (image.Image, error) {
	f, err := loadFaces()
	if err != nil {
		return nil, err
	}

	rows := len(standings)
	h := headerH + max(rows, 1)*rowH + footerH
	h = max(h, 630) // at least the classic link-preview size
	img := image.NewRGBA(image.Rect(0, 0, imgW, h))

	// Background gradient.
	for y := range h {
		t := float64(y) / float64(h-1)
		c := lerp(colBgTop, colBgBottom, t)
		for x := range imgW {
			img.SetRGBA(x, y, c)
		}
	}
	// A subtle staircase in the top-right corner, rising to the right.
	for i := range 6 {
		x0 := imgW - pad - (i+1)*46
		y0 := 40 + i*22
		fillRoundRect(img, x0, y0, imgW-pad, y0+22, 0, color.RGBA{251, 146, 60, uint8(70 - i*9)})
	}

	total := 0
	for _, s := range standings {
		total += s.Floors
	}

	eyebrow := "ALL TIME"
	if sel.Week() {
		eyebrow = strings.ToUpper(sel.Tab)
		if sel.Tab != sel.Range {
			eyebrow += "  ·  " + strings.ToUpper(sel.Range)
		}
	}
	text(img, f.small, colAccent, pad, 52, eyebrow)
	text(img, f.title, colText, pad, 104, "Reaching for the Stairs")
	metres := height.Metres(total)
	text(img, f.sub, colMuted, pad, 150,
		fmt.Sprintf("%s floors  ·  %s climbed together  ·  %s", thousands(total), fun.Metres(metres), now.Format("Mon 2 Jan 2006, 15:04")))

	// The office goal with a progress bar: for the whole period shown.
	goal := fun.OfficeGoal(metres)
	label := fmt.Sprintf("Office goal: %s  %d%%", goal.Target.Name, goal.Pct)
	text(img, f.small, colText, pad, 208, label)
	gx0 := pad + measure(f.small, label) + 24
	fillRoundRect(img, gx0, 194, imgW-pad, 208, 7, colTrack)
	if goal.Pct > 0 {
		gw := (imgW - pad - gx0) * goal.Pct / 100
		fillRoundRect(img, gx0, 194, gx0+max(gw, 14), 208, 7, colAccent)
	}

	leader := 0
	if rows > 0 {
		leader = standings[0].Floors
	}
	if rows == 0 {
		text(img, f.name, colMuted, pad, headerH+44, "No climbers yet — the stairs are waiting.")
	}

	const (
		rankX  = pad + 26
		nameX  = pad + 76
		nameW  = 400
		barX0  = 580
		barX1  = 990
		numX1  = imgW - pad - 24
		barH   = 14
		radius = 16
	)
	for i, s := range standings {
		y0 := headerH + i*rowH
		yMid := y0 + (rowH-10)/2
		fillRoundRect(img, pad, y0, imgW-pad, y0+rowH-10, radius, colCard)

		// Rank badge.
		badge := colMuted
		switch {
		case s.Floors > 0 && s.Rank == 1:
			badge = colGold
		case s.Floors > 0 && s.Rank == 2:
			badge = colSilver
		case s.Floors > 0 && s.Rank == 3:
			badge = colBronze
		}
		fillCircle(img, rankX, yMid, 20, badge)
		rs := strconv.Itoa(s.Rank)
		text(img, f.rank, colRankText, rankX-measure(f.rank, rs)/2, yMid+9, rs)

		text(img, f.name, colText, nameX, yMid+10, truncate(f.name, s.Name, nameW))

		// Progress bar relative to the leader.
		fillRoundRect(img, barX0, yMid-barH/2, barX1, yMid+barH/2, barH/2, colTrack)
		if leader > 0 && s.Floors > 0 {
			w := int(math.Round(float64(barX1-barX0) * float64(s.Floors) / float64(leader)))
			fillRoundRect(img, barX0, yMid-barH/2, barX0+max(w, barH), yMid+barH/2, barH/2, colAccent)
		}

		num := thousands(s.Floors)
		text(img, f.num, colText, numX1-measure(f.num, num), yMid+12, num)
	}

	text(img, f.small, colMuted, pad, h-40,
		"Floors risen from the ground floor toward the 12th. Proof or it didn't happen.")
	return img, nil
}

// ---------------------------------------------------------------- drawing helpers

func text(dst *image.RGBA, face font.Face, c color.Color, x, y int, s string) {
	d := font.Drawer{Dst: dst, Src: image.NewUniform(c), Face: face, Dot: fixed.P(x, y)}
	d.DrawString(s)
}

func measure(face font.Face, s string) int {
	return font.MeasureString(face, s).Round()
}

func truncate(face font.Face, s string, maxW int) string {
	if measure(face, s) <= maxW {
		return s
	}
	r := []rune(s)
	for len(r) > 1 && measure(face, string(r)+"…") > maxW {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}

func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func lerp(a, b color.RGBA, t float64) color.RGBA {
	m := func(x, y uint8) uint8 { return uint8(float64(x) + (float64(y)-float64(x))*t) }
	return color.RGBA{m(a.R, b.R), m(a.G, b.G), m(a.B, b.B), 255}
}

// blend paints c over the pixel at (x, y) with extra coverage cov (0..1), for antialiased edges.
func blend(img *image.RGBA, x, y int, c color.RGBA, cov float64) {
	if !(image.Point{x, y}.In(img.Rect)) || cov <= 0 {
		return
	}
	a := float64(c.A) / 255 * math.Min(cov, 1)
	o := img.RGBAAt(x, y)
	mix := func(dst, src uint8) uint8 { return uint8(float64(dst)*(1-a) + float64(src)*a + 0.5) }
	img.SetRGBA(x, y, color.RGBA{mix(o.R, c.R), mix(o.G, c.G), mix(o.B, c.B), 255})
}

func fillRoundRect(img *image.RGBA, x0, y0, x1, y1, r int, c color.RGBA) {
	rf := float64(r)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			// Distance from the pixel centre to the nearest corner circle centre, if in a corner.
			px, py := float64(x)+0.5, float64(y)+0.5
			cx := math.Max(float64(x0)+rf, math.Min(px, float64(x1)-rf))
			cy := math.Max(float64(y0)+rf, math.Min(py, float64(y1)-rf))
			cov := 1.0
			if r > 0 {
				cov = rf - math.Hypot(px-cx, py-cy) + 0.5
			}
			blend(img, x, y, c, cov)
		}
	}
}

func fillCircle(img *image.RGBA, cx, cy, r int, c color.RGBA) {
	for y := cy - r - 1; y <= cy+r+1; y++ {
		for x := cx - r - 1; x <= cx+r+1; x++ {
			d := math.Hypot(float64(x)+0.5-float64(cx), float64(y)+0.5-float64(cy))
			blend(img, x, y, c, float64(r)-d+0.5)
		}
	}
}
