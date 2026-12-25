package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
)

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }
func lerp(a, b, t float64) float64 { return a + (b-a)*t }

func inTriangle(x, y, ax, ay, bx, by, cx, cy float64) bool {
	d1 := (x-bx)*(ay-by) - (ax-bx)*(y-by)
	d2 := (x-cx)*(by-cy) - (bx-cx)*(y-cy)
	d3 := (x-ax)*(cy-ay) - (cx-ax)*(y-ay)
	neg := d1 < 0 || d2 < 0 || d3 < 0
	pos := d1 > 0 || d2 > 0 || d3 > 0
	return !(neg && pos)
}

func shade(u, v float64) (float64, float64, float64) {
	t := clamp01((u*0.85 + v*0.65) / 1.5)
	r := lerp(0x0a/255.0, 0x00/255.0, t)
	g := lerp(0x84/255.0, 0xb8/255.0, t)
	b := lerp(0xff/255.0, 0xd4/255.0, t)
	hl := math.Max(0, 1-math.Hypot(u-0.28, v-0.18)/0.62)
	r += 0.10 * hl
	g += 0.12 * hl
	b += 0.08 * hl
	edge := math.Hypot(u-0.5, v-0.5) / 0.7071
	k := 1 - 0.22*math.Pow(clamp01(edge), 2.4)
	if v > 0.78 {
		k *= 1 - 0.20*(v-0.78)/0.22
	}
	return clamp01(r * k), clamp01(g * k), clamp01(b * k)
}

func pixel(u, v float64, rounded bool) color.RGBA {
	r, g, b := shade(u, v)
	a := 1.0
	if rounded {
		const rad = 0.225
		qx, qy := u, v
		if u < rad {
			qx = rad
		} else if u > 1-rad {
			qx = 1 - rad
		}
		if v < rad {
			qy = rad
		} else if v > 1-rad {
			qy = 1 - rad
		}
		dd := math.Hypot(u-qx, v-qy)
		if dd > rad {
			a = 0
		} else if dd > rad-0.006 {
			a = (rad - dd) / 0.006
		}
	}
	const ax, ay, bx, by, cx, cy = 0.39, 0.28, 0.39, 0.72, 0.73, 0.5
	if a > 0 && inTriangle(u-0.012, v-0.016, ax, ay, bx, by, cx, cy) {
		r *= 0.78
		g *= 0.82
		b *= 0.88
	}
	if a > 0 && inTriangle(u, v, ax, ay, bx, by, cx, cy) {
		shadeW := 1 - 0.05*clamp01((u+v)/2)
		r, g, b = shadeW, shadeW, 1.0
	}
	R := uint8(math.Round(clamp01(r) * 255))
	G := uint8(math.Round(clamp01(g) * 255))
	B := uint8(math.Round(clamp01(b) * 255))
	A := uint8(math.Round(clamp01(a) * 255))
	return color.RGBA{R, G, B, A}
}

func render(size int, rounded bool) *image.RGBA {
	ss := 4
	if size <= 48 {
		ss = 8
	} else if size >= 256 {
		ss = 3
	}
	w, h := size*ss, size*ss
	hi := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			u := (float64(x) + 0.5) / float64(w)
			v := (float64(y) + 0.5) / float64(h)
			hi.SetRGBA(x, y, pixel(u, v, rounded))
		}
	}
	out := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var sr, sg, sb, sa, sw float64
			for j := 0; j < ss; j++ {
				for i := 0; i < ss; i++ {
					c := hi.RGBAAt(x*ss+i, y*ss+j)
					af := float64(c.A) / 255
					sr += float64(c.R) * af
					sg += float64(c.G) * af
					sb += float64(c.B) * af
					sa += af
					sw++
				}
			}
			var o color.RGBA
			if sa > 0 {
				o.R = uint8(math.Round(sr / sa))
				o.G = uint8(math.Round(sg / sa))
				o.B = uint8(math.Round(sb / sa))
			}
			o.A = uint8(math.Round(sa / sw * 255))
			out.SetRGBA(x, y, o)
		}
	}
	return out
}

func savePNG(path string, img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func saveICO(path string, pngs map[int][]byte) error {
	sizes := make([]int, 0, len(pngs))
	for s := range pngs {
		sizes = append(sizes, s)
	}
	sort.Ints(sizes)
	var out bytes.Buffer
	out.Write([]byte{0, 0, 1, 0})
	binary.Write(&out, binary.LittleEndian, uint16(len(sizes)))
	offset := 6 + 16*len(sizes)
	for _, s := range sizes {
		data := pngs[s]
		b := byte(s)
		if s >= 256 {
			b = 0
		}
		out.Write([]byte{b, b, 0, 0})
		binary.Write(&out, binary.LittleEndian, uint16(1))
		binary.Write(&out, binary.LittleEndian, uint16(32))
		binary.Write(&out, binary.LittleEndian, uint32(len(data)))
		binary.Write(&out, binary.LittleEndian, uint32(offset))
		offset += len(data)
	}
	for _, s := range sizes {
		out.Write(pngs[s])
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, out.Bytes(), 0o644)
}

func main() {
	dir := "web/icons"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	specs := []struct {
		size    int
		name    string
		rounded bool
	}{
		{32, "icon-32.png", true},
		{180, "icon-180.png", false},
		{192, "icon-192.png", true},
		{512, "icon-512.png", true},
		{192, "icon-maskable-192.png", false},
		{512, "icon-maskable-512.png", false},
	}
	for _, sp := range specs {
		if _, err := savePNG(filepath.Join(dir, sp.name), render(sp.size, sp.rounded)); err != nil {
			panic(err)
		}
	}
	ico32, err := pngBytes(render(32, true))
	if err != nil {
		panic(err)
	}
	ico48, err := pngBytes(render(48, true))
	if err != nil {
		panic(err)
	}
	if err := saveICO(filepath.Join(filepath.Dir(dir), "favicon.ico"), map[int][]byte{32: ico32, 48: ico48}); err != nil {
		panic(err)
	}
}

func pngBytes(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
