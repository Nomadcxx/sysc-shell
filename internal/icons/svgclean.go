package icons

import (
	"bytes"
	"encoding/xml"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
)

const svgNamespace = "http://www.w3.org/2000/svg"

// Bounds on a crafted document: how far a chain of gradients is followed, and
// how much one that is placed on many shapes may write.
const (
	maxSVGGradientHops = 16
	maxSVGGradientText = 4 << 20
)

// svgGradient is one gradient as written, before its href is followed.
type svgGradient struct {
	kind  string
	attrs map[string]string
	stops []map[string]string
	href  string
}

// cleanSVG rewrites a document into the subset oksvg draws. Editors save
// metadata oksvg refuses, put stop colours in a style attribute it does not
// read, let gradients inherit from one another by href, and define them after
// their first use. Without the last three a shape is painted black. It also
// misreads packed numbers, and strokes and places gradients in output pixels
// whatever the scale, so target -- the document-to-output matrix -- is folded
// into both here.
//
// ponytail: fill-rule is not honoured, because rasterx's scanner only knows
// nonzero; no icon in hicolor or breeze shows it. ok is false for a document that cannot be drawn faithfully; the caller then uses
// the raster chain.
func cleanSVG(data []byte, width, height int) (out []byte, target [6]float64, ok bool) {
	gradients, ok := svgGradients(data)
	if !ok {
		return nil, target, false
	}
	var head, defs, body bytes.Buffer
	dec := xml.NewDecoder(bytes.NewReader(data))
	var open []svgState
	placed := map[string]string{}
	inStyle := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			if head.Len() == 0 {
				return nil, target, false
			}
			head.WriteString("<defs>")
			head.Write(defs.Bytes())
			head.WriteString("</defs>")
			head.Write(body.Bytes())
			return head.Bytes(), target, true
		}
		if err != nil {
			return nil, target, false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			attrs := svgAttrs(t)
			if svgSkipped(t, attrs) {
				if err := dec.Skip(); err != nil {
					return nil, target, false
				}
				continue
			}
			if svgUnsupported(attrs) {
				return nil, target, false
			}
			matrix, ok := svgMatrix(attrs["transform"])
			if !ok {
				return nil, target, false
			}
			if len(open) == 0 {
				if target, ok = svgTarget(attrs, width, height); !ok {
					return nil, target, false
				}
				for id := range gradients {
					if !writeSVGGradient(&defs, gradients, id, id, nil) {
						return nil, target, false
					}
				}
				writeSVGStart(&head, t.Name.Local, t.Attr)
				state := svgState{name: t.Name.Local, matrix: target, width: 1, paint: map[string]string{}}
				state.apply(attrs, matrix)
				open = append(open, state)
				continue
			}
			state := open[len(open)-1]
			state.name = t.Name.Local
			state.apply(attrs, matrix)
			list := t.Attr
			for i, a := range list {
				switch {
				case a.Name.Space != "":
				case a.Name.Local == "d":
					if list[i].Value, ok = plainPath(a.Value); !ok {
						return nil, target, false
					}
				case a.Name.Local == "transform":
					list[i].Value = svgMatrixText(matrix)
				}
			}
			switch t.Name.Local {
			case "rect":
				if attrs["rx"] == "" && attrs["ry"] != "" {
					list = append(list, svgAttr("rx", attrs["ry"]))
				} else if attrs["ry"] == "" && attrs["rx"] != "" {
					list = append(list, svgAttr("ry", attrs["rx"]))
				}
				fallthrough
			case "path", "circle", "ellipse", "line", "polyline", "polygon":
				list = append(list, svgAttr("stroke-width", strconv.FormatFloat(state.width*state.scale(), 'f', -1, 64)))
				for key, id := range state.paint {
					if gradients[id].attr(gradients, "gradientUnits") != "userSpaceOnUse" {
						continue
					}
					use := id + svgMatrixText(state.matrix)
					if placed[use] == "" {
						placed[use] = "placed-" + strconv.Itoa(len(placed))
						if !writeSVGGradient(&defs, gradients, id, placed[use], &state.matrix) {
							return nil, target, false
						}
					}
					list = append(list, svgAttr(key, "url(#"+placed[use]+")"))
				}
			}
			writeSVGStart(&body, t.Name.Local, list)
			open = append(open, state)
			inStyle = t.Name.Local == "style"
		case xml.EndElement:
			body.WriteString("</" + open[len(open)-1].name + ">")
			open = open[:len(open)-1]
			inStyle = false
		case xml.CharData:
			if inStyle {
				_ = xml.EscapeText(&body, t)
			}
		}
	}
}

// svgTarget fits the root's view box in the output, centred.
func svgTarget(root map[string]string, width, height int) (m [6]float64, ok bool) {
	box, _ := svgNumbers(root["viewBox"])
	if len(box) != 4 {
		w, _ := strconv.ParseFloat(strings.TrimRight(root["width"], "pxtcm"), 64)
		h, _ := strconv.ParseFloat(strings.TrimRight(root["height"], "pxtcm"), 64)
		box = []float64{0, 0, w, h}
	}
	if box[2] <= 0 || box[3] <= 0 {
		return m, false
	}
	scale := min(float64(width)/box[2], float64(height)/box[3])
	return [6]float64{
		scale, 0, 0, scale,
		(float64(width)-box[2]*scale)/2 - box[0]*scale,
		(float64(height)-box[3]*scale)/2 - box[1]*scale,
	}, true
}

// svgState is what an element inherits that oksvg does not carry down itself.
type svgState struct {
	name   string
	matrix [6]float64
	width  float64
	paint  map[string]string // fill and stroke, where each names a gradient
}

func (s *svgState) apply(attrs map[string]string, m [6]float64) {
	s.matrix = svgMultiply(s.matrix, m)
	if w, err := strconv.ParseFloat(strings.TrimSuffix(attrs["stroke-width"], "px"), 64); err == nil {
		s.width = w
	}
	paint := map[string]string{}
	for _, key := range []string{"fill", "stroke"} {
		if v := attrs[key]; strings.HasPrefix(v, "url(") {
			paint[key] = strings.Trim(strings.TrimSuffix(v[4:], ")"), `#'" `)
		} else if v == "" && s.paint[key] != "" {
			paint[key] = s.paint[key]
		}
	}
	s.paint = paint
}

// scale is how much the element's transforms enlarge a stroke.
func (s *svgState) scale() float64 {
	return math.Sqrt(math.Abs(s.matrix[0]*s.matrix[3] - s.matrix[1]*s.matrix[2]))
}

func svgMultiply(m, n [6]float64) [6]float64 {
	return [6]float64{
		m[0]*n[0] + m[2]*n[1], m[1]*n[0] + m[3]*n[1],
		m[0]*n[2] + m[2]*n[3], m[1]*n[2] + m[3]*n[3],
		m[0]*n[4] + m[2]*n[5] + m[4], m[1]*n[4] + m[3]*n[5] + m[5],
	}
}

var (
	svgTransform = regexp.MustCompile(`(\w+)\s*\(([^)]*)\)`)
	svgNumber    = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?`)
)

// svgMatrix folds a transform list into one matrix [a b c d e f].
func svgMatrix(transform string) (m [6]float64, ok bool) {
	m = [6]float64{1, 0, 0, 1, 0, 0}
	for _, op := range svgTransform.FindAllStringSubmatch(transform, -1) {
		v, ok := svgNumbers(op[2])
		if !ok {
			return m, false
		}
		n := [6]float64{1, 0, 0, 1, 0, 0}
		switch {
		case op[1] == "matrix" && len(v) == 6:
			copy(n[:], v)
		case op[1] == "translate" && (len(v) == 1 || len(v) == 2):
			copy(n[4:], v)
		case op[1] == "scale" && len(v) == 1:
			n[0], n[3] = v[0], v[0]
		case op[1] == "scale" && len(v) == 2:
			n[0], n[3] = v[0], v[1]
		case op[1] == "rotate" && (len(v) == 1 || len(v) == 3):
			sin, cos := math.Sincos(v[0] * math.Pi / 180)
			n = [6]float64{cos, sin, -sin, cos, 0, 0}
			if len(v) == 3 {
				n[4], n[5] = v[1]-cos*v[1]+sin*v[2], v[2]-sin*v[1]-cos*v[2]
			}
		case op[1] == "skewX" && len(v) == 1:
			n[2] = math.Tan(v[0] * math.Pi / 180)
		case op[1] == "skewY" && len(v) == 1:
			n[1] = math.Tan(v[0] * math.Pi / 180)
		default:
			return m, false
		}
		m = svgMultiply(m, n)
	}
	return m, true
}

func svgMatrixText(m [6]float64) string {
	parts := make([]string, len(m))
	for i, v := range m {
		parts[i] = strconv.FormatFloat(v, 'f', -1, 64)
	}
	return "matrix(" + strings.Join(parts, " ") + ")"
}

// svgNumbers splits a list that may be packed, as in "24-3.5.5".
func svgNumbers(list string) (v []float64, ok bool) {
	for list = strings.TrimLeft(list, svgSpace); list != ""; list = strings.TrimLeft(list, svgSpace) {
		text := svgNumber.FindString(list)
		n, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, false
		}
		v = append(v, n)
		list = list[len(text):]
	}
	return v, true
}

const svgSpace = " ,\n\t\r"

// plainPath spells path data out with every number apart. Exporters pack it --
// "a1 1 0 01.5.5" is seven arguments -- and oksvg drops what it cannot split.
// Each arc gets its own command, because oksvg gives every arc of a run the
// first one's radii and end point.
func plainPath(d string) (string, bool) {
	var b strings.Builder
	arc, arg := byte(0), 0
	for i := 0; i < len(d); {
		c := d[i]
		switch {
		case c == ' ' || c == ',' || c == '\n' || c == '\t' || c == '\r':
			i++
		case strings.IndexByte("mMlLhHvVcCsSqQtTaAzZ", c) >= 0:
			b.WriteByte(c)
			arc, arg = 0, 0
			if c == 'a' || c == 'A' {
				arc = c
			}
			i++
		case arc != 0 && (arg%7 == 3 || arg%7 == 4):
			if c != '0' && c != '1' {
				return "", false
			}
			b.WriteByte(' ')
			b.WriteByte(c)
			arg++
			i++
		default:
			n := svgNumber.FindString(d[i:])
			if n == "" {
				return "", false
			}
			if arc != 0 && arg > 0 && arg%7 == 0 {
				b.WriteByte(arc)
			}
			b.WriteByte(' ')
			b.WriteString(strings.ToLower(strings.TrimPrefix(n, "+")))
			arg++
			i += len(n)
		}
	}
	return b.String(), true
}

func svgAttr(name, value string) xml.Attr {
	return xml.Attr{Name: xml.Name{Local: name}, Value: value}
}

// svgSkipped drops what draws nothing: editor data, hidden elements, and the
// gradients that writeSVGGradient has already written.
func svgSkipped(t xml.StartElement, attrs map[string]string) bool {
	if t.Name.Space != "" && t.Name.Space != svgNamespace {
		return true
	}
	switch t.Name.Local {
	case "metadata", "title", "desc", "linearGradient", "radialGradient", "filter", "clipPath", "script":
		return true
	}
	return attrs["display"] == "none" || attrs["visibility"] == "hidden"
}

// svgUnsupported reports an effect oksvg would silently ignore, leaving a hard
// black shape where a soft shadow or a cut-out belongs. A clip path is let
// through: icons use it to trim to the canvas, which happens anyway.
func svgUnsupported(attrs map[string]string) bool {
	for _, key := range []string{"filter", "mask"} {
		if v := attrs[key]; v != "" && v != "none" {
			return true
		}
	}
	return false
}

// svgAttrs is an element's presentation: its attributes, overridden by its
// style attribute as CSS has it.
func svgAttrs(t xml.StartElement) map[string]string {
	attrs := map[string]string{}
	style := ""
	for _, a := range t.Attr {
		switch {
		case a.Name.Local == "href":
			attrs["href"] = a.Value
		case a.Name.Space != "":
		case a.Name.Local == "style":
			style = a.Value
		default:
			attrs[a.Name.Local] = a.Value
		}
	}
	for _, rule := range strings.Split(style, ";") {
		if k, v, found := strings.Cut(rule, ":"); found {
			attrs[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return attrs
}

func svgGradients(data []byte) (map[string]svgGradient, bool) {
	gradients := map[string]svgGradient{}
	dec := xml.NewDecoder(bytes.NewReader(data))
	id := ""
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return gradients, true
		}
		if err != nil {
			return nil, false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "linearGradient", "radialGradient":
				attrs := svgAttrs(t)
				id = attrs["id"]
				href := strings.TrimPrefix(attrs["href"], "#")
				delete(attrs, "href")
				gradients[id] = svgGradient{kind: t.Name.Local, attrs: attrs, href: href}
			case "stop":
				if g, found := gradients[id]; found {
					g.stops = append(g.stops, svgAttrs(t))
					gradients[id] = g
				}
			}
		case xml.EndElement:
			if t.Name.Local == "linearGradient" || t.Name.Local == "radialGradient" {
				id = ""
			}
		}
	}
}

// attr is a gradient's own attribute or the one it inherits.
func (g svgGradient) attr(all map[string]svgGradient, key string) string {
	for range maxSVGGradientHops {
		if v, set := g.attrs[key]; set {
			return v
		}
		next, found := all[g.href]
		if !found {
			break
		}
		g = next
	}
	return ""
}

// writeSVGGradient writes one gradient as name, with what it inherits filled
// in and, for one placed on a shape, that shape's matrix folded in. One that
// ends up without stops paints nothing and is left out.
func writeSVGGradient(b *bytes.Buffer, all map[string]svgGradient, id, name string, on *[6]float64) bool {
	g := all[id]
	stops := g.stops
	for from, hops := g, 0; len(stops) == 0 && hops < maxSVGGradientHops; hops++ {
		from = all[from.href]
		stops = from.stops
	}
	if len(stops) == 0 {
		return true
	}
	matrix, ok := svgMatrix(g.attr(all, "gradientTransform"))
	if !ok || b.Len() > maxSVGGradientText {
		return false
	}
	if on != nil {
		matrix = svgMultiply(*on, matrix)
	}
	list := []xml.Attr{svgAttr("id", name), svgAttr("gradientTransform", svgMatrixText(matrix))}
	for _, k := range []string{"x1", "y1", "x2", "y2", "cx", "cy", "r", "fx", "fy", "gradientUnits", "spreadMethod"} {
		if v := g.attr(all, k); v != "" {
			list = append(list, svgAttr(k, v))
		}
	}
	writeSVGStart(b, g.kind, list)
	if len(stops) == 1 {
		stops = append(stops[:1:1], stops[0])
	}
	for _, stop := range stops {
		if b.Len() > maxSVGGradientText {
			return false
		}
		color, offset := stop["stop-color"], stop["offset"]
		if color == "" {
			color = "#000000"
		}
		if offset == "" {
			offset = "0"
		}
		list := []xml.Attr{svgAttr("offset", offset), svgAttr("stop-color", color)}
		if v := stop["stop-opacity"]; v != "" {
			list = append(list, svgAttr("stop-opacity", v))
		}
		writeSVGStart(b, "stop", list)
		b.WriteString("</stop>")
	}
	b.WriteString("</" + g.kind + ">")
	return true
}

func writeSVGStart(b *bytes.Buffer, name string, attrs []xml.Attr) {
	b.WriteString("<" + name)
	for _, a := range attrs {
		if a.Name.Local == "xmlns" || a.Name.Space != "" && a.Name.Local != "href" {
			continue
		}
		b.WriteString(" " + a.Name.Local + `="`)
		_ = xml.EscapeText(b, []byte(a.Value))
		b.WriteString(`"`)
	}
	b.WriteString(">")
}
