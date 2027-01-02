package qr

import (
	"fmt"
	"strings"
)

var (
	gfExp [512]int
	gfLog [256]int
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = x
		gfLog[x] = i
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
}

func gfMul(a, b int) int {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[gfLog[a]+gfLog[b]]
}

func rsGenerator(degree int) []int {
	poly := []int{1}
	for i := 0; i < degree; i++ {
		root := gfExp[i]
		nxt := make([]int, len(poly)+1)
		for j, coef := range poly {
			nxt[j] ^= coef
			nxt[j+1] ^= gfMul(coef, root)
		}
		poly = nxt
	}
	return poly
}

func rsRemainder(data []int, ecLen int) []int {
	gen := rsGenerator(ecLen)
	rem := make([]int, ecLen)
	for _, b := range data {
		factor := b ^ rem[0]
		copy(rem, rem[1:])
		rem[ecLen-1] = 0
		if factor != 0 {
			for j := 0; j < ecLen; j++ {
				rem[j] ^= gfMul(gen[j+1], factor)
			}
		}
	}
	return rem
}

type versionSpec struct {
	size        int
	totalDataCW int
	ecCWTotal   int
	numBlocks   int
	align       []int
}

var versions = map[int]versionSpec{
	1: {21, 19, 7, 1, nil},
	2: {25, 34, 10, 1, []int{6, 18}},
	3: {29, 55, 15, 1, []int{6, 22}},
	4: {33, 80, 20, 1, []int{6, 26}},
	5: {37, 108, 26, 1, []int{6, 30}},
	6: {41, 136, 36, 2, []int{6, 34}},
}

func selectVersion(byteLen int) (int, error) {
	for v := 1; v <= 6; v++ {
		if 4+8+8*byteLen <= versions[v].totalDataCW*8 {
			return v, nil
		}
	}
	return 0, fmt.Errorf("строка слишком длинная для QR версий 1–6 (%d байт)", byteLen)
}

func encodeData(payload []byte, version int) []int {
	spec := versions[version]
	var bits []int
	push := func(val, width int) {
		for shift := width - 1; shift >= 0; shift-- {
			bits = append(bits, (val>>shift)&1)
		}
	}

	push(0b0100, 4) // Byte mode
	push(len(payload), 8)
	for _, b := range payload {
		push(int(b), 8)
	}

	capBits := spec.totalDataCW * 8
	term := capBits - len(bits)
	if term > 4 {
		term = 4
	}
	push(0, term)
	for len(bits)%8 != 0 {
		bits = append(bits, 0)
	}

	dataCW := make([]int, 0, spec.totalDataCW)
	for i := 0; i < len(bits); i += 8 {
		val := 0
		for j := 0; j < 8; j++ {
			val = (val << 1) | bits[i+j]
		}
		dataCW = append(dataCW, val)
	}
	padBytes := [2]int{0xEC, 0x11}
	for idx := 0; len(dataCW) < spec.totalDataCW; idx++ {
		dataCW = append(dataCW, padBytes[idx&1])
	}

	blockDataLen := spec.totalDataCW / spec.numBlocks
	blockECLen := spec.ecCWTotal / spec.numBlocks

	dataBlocks := make([][]int, spec.numBlocks)
	ecBlocks := make([][]int, spec.numBlocks)
	for b := 0; b < spec.numBlocks; b++ {
		chunk := dataCW[b*blockDataLen : (b+1)*blockDataLen]
		dataBlocks[b] = chunk
		ecBlocks[b] = rsRemainder(chunk, blockECLen)
	}

	res := make([]int, 0, spec.totalDataCW+spec.ecCWTotal)
	for i := 0; i < blockDataLen; i++ {
		for _, blk := range dataBlocks {
			res = append(res, blk[i])
		}
	}
	for i := 0; i < blockECLen; i++ {
		for _, blk := range ecBlocks {
			res = append(res, blk[i])
		}
	}
	return res
}

func FormatBits(mask int) int {
	data := (0b01 << 3) | (mask & 0b111) // Level L = 01
	rem := data << 10
	const gen = 0b10100110111
	for i := 14; i >= 10; i-- {
		if (rem>>i)&1 != 0 {
			rem ^= gen << (i - 10)
		}
	}
	return ((data << 10) | rem) ^ 0x5412
}

func maskFn(mask, r, c int) bool {
	switch mask {
	case 0:
		return (r+c)%2 == 0
	case 1:
		return r%2 == 0
	case 2:
		return c%3 == 0
	case 3:
		return (r+c)%3 == 0
	case 4:
		return (r/2+c/3)%2 == 0
	case 5:
		return ((r*c)%2 + (r*c)%3) == 0
	case 6:
		return (((r*c)%2 + (r*c)%3) % 2) == 0
	default:
		return (((r+c)%2 + (r*c)%3) % 2) == 0
	}
}

func penalty(m [][]int) int {
	n := len(m)
	score := 0
	for r := 0; r < n; r++ {
		run := 1
		for c := 1; c < n; c++ {
			if m[r][c] == m[r][c-1] {
				run++
			} else {
				if run >= 5 {
					score += 3 + (run - 5)
				}
				run = 1
			}
		}
		if run >= 5 {
			score += 3 + (run - 5)
		}
	}
	for c := 0; c < n; c++ {
		run := 1
		for r := 1; r < n; r++ {
			if m[r][c] == m[r-1][c] {
				run++
			} else {
				if run >= 5 {
					score += 3 + (run - 5)
				}
				run = 1
			}
		}
		if run >= 5 {
			score += 3 + (run - 5)
		}
	}
	for r := 0; r < n-1; r++ {
		for c := 0; c < n-1; c++ {
			v := m[r][c]
			if v == m[r][c+1] && v == m[r+1][c] && v == m[r+1][c+1] {
				score += 3
			}
		}
	}
	dark := 0
	for r := 0; r < n; r++ {
		for c := 0; c < n; c++ {
			dark += m[r][c]
		}
	}
	pct := (dark * 100) / (n * n)
	diff := pct - 50
	if diff < 0 {
		diff = -diff
	}
	score += (diff / 5) * 10
	return score
}

func placeFormat(m [][]int, mask int) {
	n := len(m)
	bits := FormatBits(mask)
	bit := func(i int) int { return (bits >> (14 - i)) & 1 }

	coordsA := [15][2]int{
		{8, 0}, {8, 1}, {8, 2}, {8, 3}, {8, 4}, {8, 5}, {8, 7}, {8, 8},
		{7, 8}, {5, 8}, {4, 8}, {3, 8}, {2, 8}, {1, 8}, {0, 8},
	}
	coordsB := [15][2]int{
		{n - 1, 8}, {n - 2, 8}, {n - 3, 8}, {n - 4, 8}, {n - 5, 8}, {n - 6, 8}, {n - 7, 8},
		{8, n - 8}, {8, n - 7}, {8, n - 6}, {8, n - 5}, {8, n - 4}, {8, n - 3}, {8, n - 2}, {8, n - 1},
	}
	for i := 0; i < 15; i++ {
		m[coordsA[i][0]][coordsA[i][1]] = bit(i)
		m[coordsB[i][0]][coordsB[i][1]] = bit(i)
	}
}

func MakeMatrix(text string) ([][]int, error) {
	payload := []byte(text)
	version, err := selectVersion(len(payload))
	if err != nil {
		return nil, err
	}
	spec := versions[version]
	n := spec.size
	codewords := encodeData(payload, version)

	base := make([][]int, n)
	reserved := make([][]bool, n)
	for i := 0; i < n; i++ {
		base[i] = make([]int, n)
		reserved[i] = make([]bool, n)
	}

	setFunc := func(r, c, v int) {
		if r >= 0 && r < n && c >= 0 && c < n {
			base[r][c] = v
			reserved[r][c] = true
		}
	}

	drawFinder := func(tr, tc int) {
		for dr := -1; dr <= 7; dr++ {
			for dc := -1; dc <= 7; dc++ {
				inOuter := dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6
				isBorder := dr == 0 || dr == 6 || dc == 0 || dc == 6
				isCenter := dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4
				val := 0
				if inOuter && (isBorder || isCenter) {
					val = 1
				}
				setFunc(tr+dr, tc+dc, val)
			}
		}
	}
	drawFinder(0, 0)
	drawFinder(0, n-7)
	drawFinder(n-7, 0)

	for i := 8; i < n-8; i++ {
		val := 0
		if i%2 == 0 {
			val = 1
		}
		setFunc(6, i, val)
		setFunc(i, 6, val)
	}

	for _, ar := range spec.align {
		for _, ac := range spec.align {
			if reserved[ar][ac] {
				continue
			}
			for dr := -2; dr <= 2; dr++ {
				for dc := -2; dc <= 2; dc++ {
					ad := dr
					if ad < 0 {
						ad = -ad
					}
					bc := dc
					if bc < 0 {
						bc = -bc
					}
					mx := ad
					if bc > mx {
						mx = bc
					}
					val := 0
					if mx == 0 || mx == 2 {
						val = 1
					}
					setFunc(ar+dr, ac+dc, val)
				}
			}
		}
	}

	for i := 0; i < 9; i++ {
		reserved[8][i] = true
		reserved[i][8] = true
	}
	for i := n - 8; i < n; i++ {
		reserved[8][i] = true
		reserved[i][8] = true
	}
	setFunc(4*version+9, 8, 1)

	dataBits := make([]int, 0, len(codewords)*8)
	for _, cw := range codewords {
		for shift := 7; shift >= 0; shift-- {
			dataBits = append(dataBits, (cw>>shift)&1)
		}
	}

	bitIdx := 0
	upward := true
	for col := n - 1; col > 0; col -= 2 {
		if col == 6 {
			col--
		}
		for step := 0; step < n; step++ {
			r := step
			if upward {
				r = n - 1 - step
			}
			for _, c := range [2]int{col, col - 1} {
				if !reserved[r][c] {
					if bitIdx < len(dataBits) {
						base[r][c] = dataBits[bitIdx]
					}
					bitIdx++
				}
			}
		}
		upward = !upward
	}

	var best [][]int
	bestScore := 1 << 30
	for mask := 0; mask < 8; mask++ {
		cand := make([][]int, n)
		for r := 0; r < n; r++ {
			cand[r] = make([]int, n)
			copy(cand[r], base[r])
			for c := 0; c < n; c++ {
				if !reserved[r][c] && maskFn(mask, r, c) {
					cand[r][c] ^= 1
				}
			}
		}
		placeFormat(cand, mask)
		sc := penalty(cand)
		if sc < bestScore {
			bestScore = sc
			best = cand
		}
	}
	return best, nil
}

func RenderSVG(text string, border int) (string, error) {
	m, err := MakeMatrix(text)
	if err != nil {
		return "", err
	}
	n := len(m)
	size := n + border*2
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#ffffff"/><g fill="#111827">`, size, size, size, size)
	for r := 0; r < n; r++ {
		c := 0
		for c < n {
			if m[r][c] == 1 {
				start := c
				for c < n && m[r][c] == 1 {
					c++
				}
				fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%d" height="1"/>`, start+border, r+border, c-start)
			} else {
				c++
			}
		}
	}
	b.WriteString(`</g></svg>`)
	return b.String(), nil
}
