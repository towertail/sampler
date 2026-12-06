package collect

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// gpuClient is one IORegistry GPU user client.
type gpuClient struct {
	ID  uint64 // IORegistryEntryID
	PID int32  // from IOUserClientCreator
	NS  uint64 // sum of AppUsage[].accumulatedGPUTime, in ns
}

// gpuReading is one read of all GPU user clients.
type gpuReading struct {
	At      time.Time
	Clients []gpuClient
}

// gpuReader reads the GPU user clients of the host.
type gpuReader interface {
	ReadGPU() ([]gpuClient, error)
}

// gpuPercents returns the GPU busy time of each pid, in percent of wall
// time, between two readings. A client that is new in b, missing in b or
// has a lower counter does not count.
func gpuPercents(a, b gpuReading) map[int32]float64 {
	wall := b.At.Sub(a.At)
	if wall <= 0 {
		return nil
	}
	before := make(map[uint64]gpuClient, len(a.Clients))
	for _, c := range a.Clients {
		before[c.ID] = c
	}
	out := make(map[int32]float64)
	for _, c := range b.Clients {
		old, ok := before[c.ID]
		if !ok || old.PID != c.PID || c.NS < old.NS {
			continue
		}
		out[c.PID] += float64(c.NS-old.NS) / float64(wall.Nanoseconds()) * 100
	}
	return out
}

// parseIORegGPU decodes the output of `ioreg -a`. It keeps each dict that
// has IOUserClientCreator and AppUsage, at any depth of
// IORegistryEntryChildren.
func parseIORegGPU(plist []byte) ([]gpuClient, error) {
	d := xml.NewDecoder(bytes.NewReader(plist))
	root, err := plistRoot(d)
	if err != nil {
		return nil, fmt.Errorf("ioreg plist: %w", err)
	}
	var out []gpuClient
	collectGPUClients(root, &out)
	return out, nil
}

func collectGPUClients(v any, out *[]gpuClient) {
	switch n := v.(type) {
	case []any:
		for _, e := range n {
			collectGPUClients(e, out)
		}
	case map[string]any:
		if c, ok := gpuClientOf(n); ok {
			*out = append(*out, c)
		}
		collectGPUClients(n["IORegistryEntryChildren"], out)
	}
}

func gpuClientOf(m map[string]any) (gpuClient, bool) {
	creator, _ := m["IOUserClientCreator"].(string)
	usage, hasUsage := m["AppUsage"].([]any)
	id, hasID := m["IORegistryEntryID"].(uint64)
	if creator == "" || !hasUsage || !hasID {
		return gpuClient{}, false
	}
	rest, ok := strings.CutPrefix(creator, "pid ")
	num, _, _ := strings.Cut(rest, ",")
	pid, err := strconv.ParseInt(strings.TrimSpace(num), 10, 32)
	if !ok || err != nil {
		return gpuClient{}, false
	}
	c := gpuClient{ID: id, PID: int32(pid)}
	for _, u := range usage {
		if um, ok := u.(map[string]any); ok {
			ns, _ := um["accumulatedGPUTime"].(uint64)
			c.NS += ns
		}
	}
	return c, true
}

// plistRoot decodes the first value inside <plist>. Dict is
// map[string]any, array is []any, integer is uint64 (int64 when
// negative), string is string. Other types are kept as strings or bool.
func plistRoot(d *xml.Decoder) (any, error) {
	for {
		tok, err := d.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, errors.New("no plist element")
			}
			return nil, err
		}
		if s, ok := tok.(xml.StartElement); ok && s.Name.Local == "plist" {
			break
		}
	}
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, err
		}
		if s, ok := tok.(xml.StartElement); ok {
			return plistValue(d, s)
		}
	}
}

func plistValue(d *xml.Decoder, start xml.StartElement) (any, error) {
	switch start.Name.Local {
	case "dict":
		m := map[string]any{}
		var key string
		for {
			tok, err := d.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.EndElement:
				return m, nil
			case xml.StartElement:
				if t.Name.Local == "key" {
					if key, err = plistText(d); err != nil {
						return nil, err
					}
					continue
				}
				v, err := plistValue(d, t)
				if err != nil {
					return nil, err
				}
				m[key] = v
			}
		}
	case "array":
		a := []any{}
		for {
			tok, err := d.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.EndElement:
				return a, nil
			case xml.StartElement:
				v, err := plistValue(d, t)
				if err != nil {
					return nil, err
				}
				a = append(a, v)
			}
		}
	case "true", "false":
		return start.Name.Local == "true", d.Skip()
	case "integer":
		s, err := plistText(d)
		if err != nil {
			return nil, err
		}
		if u, err := strconv.ParseUint(s, 10, 64); err == nil {
			return u, nil
		}
		return strconv.ParseInt(s, 10, 64)
	default:
		return plistText(d)
	}
}

// plistText reads the text of the current element and its end tag.
func plistText(d *xml.Decoder) (string, error) {
	var sb strings.Builder
	for {
		tok, err := d.Token()
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.CharData:
			sb.Write(t)
		case xml.EndElement:
			return strings.TrimSpace(sb.String()), nil
		case xml.StartElement:
			return "", fmt.Errorf("unexpected element %q", t.Name.Local)
		}
	}
}
