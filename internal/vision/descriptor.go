package vision

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"

	"golang.org/x/image/webp"
)

const (
	gridSize     = 96
	colorBinsL   = 4
	colorBinsA   = 4
	colorBinsB   = 3
	colorHistDim = colorBinsL * colorBinsA * colorBinsB // 48
	spatialGrid  = 4
	spatialDim   = spatialGrid * spatialGrid * 3 // 48
	hogBins      = 4
	hogDim       = spatialGrid * spatialGrid * hogBins // 64
)

// Descriptor encodes perceptual color, spatial layout, edge-orientation structure, and dHash.
type Descriptor struct {
	ColorHist  [colorHistDim]float32
	SpatialLab [spatialDim]float32
	EdgeHoG    [hogDim]float32
	DHash      uint64
}

type rgbPixel struct {
	r, g, b float64
}

type labPixel struct {
	l, a, b float64
}

// DecodeImage decodes JPEG, PNG, GIF, or WebP image bytes.
func DecodeImage(data []byte) (image.Image, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("empty image payload")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err == nil {
		return img, nil
	}
	if webpImg, werr := webp.Decode(bytes.NewReader(data)); werr == nil {
		return webpImg, nil
	}
	return nil, fmt.Errorf("unsupported or corrupt image: %w", err)
}

// ComputeDescriptor extracts a single normalized visual descriptor from raw image bytes.
func ComputeDescriptor(data []byte) (Descriptor, error) {
	img, err := DecodeImage(data)
	if err != nil {
		return Descriptor{}, err
	}
	resized := resizeBilinear(img, img.Bounds(), gridSize, gridSize)
	return descriptorFromGrid(resized), nil
}

// ComputeQueryViews extracts 3 descriptors (full, center-cropped, horizontally mirrored)
// so queries taken from different framing or facing direction still match accurately.
func ComputeQueryViews(data []byte) ([]Descriptor, error) {
	img, err := DecodeImage(data)
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	full := resizeBilinear(img, b, gridSize, gridSize)

	w, h := b.Dx(), b.Dy()
	cx := b.Min.X + (w*14)/100
	cy := b.Min.Y + (h*14)/100
	cw := (w * 72) / 100
	ch := (h * 72) / 100
	if cw < 16 || ch < 16 {
		cw, ch = w, h
		cx, cy = b.Min.X, b.Min.Y
	}
	centerRect := image.Rect(cx, cy, cx+cw, cy+ch)
	cropped := resizeBilinear(img, centerRect, gridSize, gridSize)
	flipped := flipHorizontal(full, gridSize, gridSize)

	return []Descriptor{
		descriptorFromGrid(full),
		descriptorFromGrid(cropped),
		descriptorFromGrid(flipped),
	}, nil
}

// Similarity compares a query descriptor against a catalog descriptor and returns [0..1].
func Similarity(q, t Descriptor) float64 {
	colorSim := cosineSim(q.ColorHist[:], t.ColorHist[:])
	spatialSim := cosineSim(q.SpatialLab[:], t.SpatialLab[:])
	hogSim := cosineSim(q.EdgeHoG[:], t.EdgeHoG[:])
	hashSim := 1.0 - float64(hamming64(q.DHash, t.DHash))/64.0

	// Combined perceptual colorway + layout + edge silhouette + dHash score
	return 0.38*colorSim + 0.22*spatialSim + 0.30*hogSim + 0.10*hashSim
}

// BestSimilarity compares all query views against a target descriptor and returns the peak score.
func BestSimilarity(views []Descriptor, target Descriptor) float64 {
	best := 0.0
	for _, v := range views {
		if s := Similarity(v, target); s > best {
			best = s
		}
	}
	return best
}

func descriptorFromGrid(rgb []rgbPixel) Descriptor {
	var d Descriptor
	n := gridSize * gridSize
	labs := make([]labPixel, n)
	luma := make([]float64, n)

	for i, p := range rgb {
		labs[i] = rgbToLab(p.r, p.g, p.b)
		luma[i] = 0.299*p.r + 0.587*p.g + 0.114*p.b
	}

	// Estimate border background color (outer 5px ring) to suppress studio/wall backgrounds
	var bgL, bgA, bgB, bgCnt float64
	for y := 0; y < gridSize; y++ {
		for x := 0; x < gridSize; x++ {
			if x < 5 || x >= gridSize-5 || y < 5 || y >= gridSize-5 {
				lp := labs[y*gridSize+x]
				bgL += lp.l
				bgA += lp.a
				bgB += lp.b
				bgCnt++
			}
		}
	}
	bgLab := labPixel{l: bgL / bgCnt, a: bgA / bgCnt, b: bgB / bgCnt}

	weights := make([]float64, n)
	cellSize := gridSize / spatialGrid // 24
	var cellWeights [spatialGrid * spatialGrid]float64

	for y := 0; y < gridSize; y++ {
		dy := (float64(y) - float64(gridSize)/2.0) / (float64(gridSize) / 2.0)
		cy := y / cellSize
		for x := 0; x < gridSize; x++ {
			dx := (float64(x) - float64(gridSize)/2.0) / (float64(gridSize) / 2.0)
			cx := x / cellSize
			idx := y*gridSize + x
			lp := labs[idx]

			distBg := math.Sqrt(
				(lp.l-bgLab.l)*(lp.l-bgLab.l) +
					(lp.a-bgLab.a)*(lp.a-bgLab.a) +
					(lp.b-bgLab.b)*(lp.b-bgLab.b),
			)
			salience := 0.15
			if distBg > 12.0 {
				salience = 1.0
			} else if distBg > 5.0 {
				salience = 0.15 + 0.85*((distBg-5.0)/7.0)
			}
			centerPrior := math.Max(0.55, 1.0-0.35*(dx*dx+dy*dy))
			w := salience * centerPrior
			weights[idx] = w

			// 1. CIE Lab foreground-weighted color histogram
			lBin := clampInt(int(lp.l/100.0*float64(colorBinsL)), 0, colorBinsL-1)
			aBin := clampInt(int(((lp.a+80.0)/160.0)*float64(colorBinsA)), 0, colorBinsA-1)
			bBin := clampInt(int(((lp.b+80.0)/160.0)*float64(colorBinsB)), 0, colorBinsB-1)
			hIdx := (lBin*colorBinsA+aBin)*colorBinsB + bBin
			d.ColorHist[hIdx] += float32(w)

			// 2. Spatial Lab grid accumulators
			cIdx := cy*spatialGrid + cx
			cellWeights[cIdx] += w
			d.SpatialLab[cIdx*3+0] += float32((lp.l/100.0 - 0.5) * w)
			d.SpatialLab[cIdx*3+1] += float32((lp.a / 80.0) * w)
			d.SpatialLab[cIdx*3+2] += float32((lp.b / 80.0) * w)
		}
	}

	for c := 0; c < spatialGrid*spatialGrid; c++ {
		if cellWeights[c] > 0 {
			inv := float32(1.0 / cellWeights[c])
			d.SpatialLab[c*3+0] *= inv
			d.SpatialLab[c*3+1] *= inv
			d.SpatialLab[c*3+2] *= inv
		}
	}

	// 3. Spatial Sobel Edge Orientation Histogram (HoG)
	for y := 1; y < gridSize-1; y++ {
		cy := y / cellSize
		for x := 1; x < gridSize-1; x++ {
			cx := x / cellSize
			gx := -luma[(y-1)*gridSize+(x-1)] + luma[(y-1)*gridSize+(x+1)] -
				2*luma[y*gridSize+(x-1)] + 2*luma[y*gridSize+(x+1)] -
				luma[(y+1)*gridSize+(x-1)] + luma[(y+1)*gridSize+(x+1)]
			gy := -luma[(y-1)*gridSize+(x-1)] - 2*luma[(y-1)*gridSize+x] - luma[(y-1)*gridSize+(x+1)] +
				luma[(y+1)*gridSize+(x-1)] + 2*luma[(y+1)*gridSize+x] + luma[(y+1)*gridSize+(x+1)]

			mag := math.Hypot(gx, gy)
			if mag < 0.04 {
				continue
			}
			// Unsigned orientation [0, pi) mapped to 4 bins
			angle := math.Atan2(gy, gx)
			if angle < 0 {
				angle += math.Pi
			}
			oBin := clampInt(int(angle/math.Pi*float64(hogBins)), 0, hogBins-1)
			cIdx := cy*spatialGrid + cx
			w := 0.35 + 0.65*weights[y*gridSize+x]
			d.EdgeHoG[cIdx*hogBins+oBin] += float32(mag * w)
		}
	}

	l2Normalize(d.ColorHist[:])
	l2Normalize(d.SpatialLab[:])
	l2Normalize(d.EdgeHoG[:])

	// 4. 8x8 Difference Hash (9x8 downsampled luminance)
	d.DHash = computeDHashFromLuma(luma)
	return d
}

func computeDHashFromLuma(luma []float64) uint64 {
	var small [8][9]float64
	stepY := gridSize / 8
	stepX := gridSize / 9
	for y := 0; y < 8; y++ {
		for x := 0; x < 9; x++ {
			var sum, cnt float64
			for dy := 0; dy < stepY; dy++ {
				for dx := 0; dx < stepX; dx++ {
					py := y*stepY + dy
					px := x*stepX + dx
					if py < gridSize && px < gridSize {
						sum += luma[py*gridSize+px]
						cnt++
					}
				}
			}
			if cnt > 0 {
				small[y][x] = sum / cnt
			}
		}
	}
	var hash uint64
	bit := 0
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			if small[y][x] > small[y][x+1] {
				hash |= 1 << bit
			}
			bit++
		}
	}
	return hash
}

func resizeBilinear(img image.Image, rect image.Rectangle, dstW, dstH int) []rgbPixel {
	out := make([]rgbPixel, dstW*dstH)
	srcW := rect.Dx()
	srcH := rect.Dy()
	if srcW <= 0 || srcH <= 0 {
		return out
	}

	for y := 0; y < dstH; y++ {
		fy := (float64(y)+0.5)*float64(srcH)/float64(dstH) - 0.5
		y0 := clampInt(int(math.Floor(fy)), 0, srcH-1)
		y1 := clampInt(y0+1, 0, srcH-1)
		wy := fy - float64(y0)
		if wy < 0 {
			wy = 0
		}

		for x := 0; x < dstW; x++ {
			fx := (float64(x)+0.5)*float64(srcW)/float64(dstW) - 0.5
			x0 := clampInt(int(math.Floor(fx)), 0, srcW-1)
			x1 := clampInt(x0+1, 0, srcW-1)
			wx := fx - float64(x0)
			if wx < 0 {
				wx = 0
			}

			r00, g00, b00 := sampleWhiteComposited(img, rect.Min.X+x0, rect.Min.Y+y0)
			r10, g10, b10 := sampleWhiteComposited(img, rect.Min.X+x1, rect.Min.Y+y0)
			r01, g01, b01 := sampleWhiteComposited(img, rect.Min.X+x0, rect.Min.Y+y1)
			r11, g11, b11 := sampleWhiteComposited(img, rect.Min.X+x1, rect.Min.Y+y1)

			w00 := (1 - wx) * (1 - wy)
			w10 := wx * (1 - wy)
			w01 := (1 - wx) * wy
			w11 := wx * wy

			out[y*dstW+x] = rgbPixel{
				r: r00*w00 + r10*w10 + r01*w01 + r11*w11,
				g: g00*w00 + g10*w10 + g01*w01 + g11*w11,
				b: b00*w00 + b10*w10 + b01*w01 + b11*w11,
			}
		}
	}
	return out
}

func sampleWhiteComposited(img image.Image, x, y int) (float64, float64, float64) {
	r, g, b, a := img.At(x, y).RGBA()
	if a == 0 {
		return 1.0, 1.0, 1.0
	}
	af := float64(a) / 65535.0
	rf := (float64(r) / 65535.0) + (1.0 - af)
	gf := (float64(g) / 65535.0) + (1.0 - af)
	bf := (float64(b) / 65535.0) + (1.0 - af)
	return clamp01(rf), clamp01(gf), clamp01(bf)
}

func flipHorizontal(src []rgbPixel, w, h int) []rgbPixel {
	out := make([]rgbPixel, len(src))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			out[y*w+(w-1-x)] = src[y*w+x]
		}
	}
	return out
}

func rgbToLab(r, g, b float64) labPixel {
	lin := func(c float64) float64 {
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	rl, gl, bl := lin(r), lin(g), lin(b)
	// sRGB to XYZ (D65)
	x := (0.4124564*rl + 0.3575761*gl + 0.1804375*bl) / 0.95047
	y := (0.2126729*rl + 0.7151522*gl + 0.0721750*bl) / 1.00000
	z := (0.0193339*rl + 0.1191920*gl + 0.9503041*bl) / 1.08883

	f := func(t float64) float64 {
		if t > 0.008856 {
			return math.Cbrt(t)
		}
		return 7.787*t + 16.0/116.0
	}
	fx, fy, fz := f(x), f(y), f(z)
	return labPixel{
		l: 116.0*fy - 16.0,
		a: 500.0 * (fx - fy),
		b: 200.0 * (fy - fz),
	}
}

func l2Normalize(vec []float32) {
	var sum float64
	for _, v := range vec {
		sum += float64(v) * float64(v)
	}
	if sum <= 1e-12 {
		return
	}
	inv := float32(1.0 / math.Sqrt(sum))
	for i := range vec {
		vec[i] *= inv
	}
}

func cosineSim(a, b []float32) float64 {
	var dot float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
	}
	if dot < 0 {
		return 0
	}
	if dot > 1 {
		return 1
	}
	return dot
}

func hamming64(a, b uint64) int {
	x := a ^ b
	count := 0
	for x != 0 {
		x &= x - 1
		count++
	}
	return count
}

func clampInt(v, minV, maxV int) int {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
