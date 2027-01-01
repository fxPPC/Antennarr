package guide

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/xml"
	"errors"
	"golang.org/x/text/encoding/charmap"
	"io"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	maxGuideBytes          = 64 << 20
	maxAccountGuideBytes   = 256 << 20
	maxAccountElementBytes = 1 << 20
)

type xmltvLimit string

func (limit xmltvLimit) Error() string { return string(limit) }

const errXMLTVBytes = xmltvLimit("XMLTV exceeds the 64 MiB download or decompression limit.")
const errAccountGuideBytes = xmltvLimit("Account XMLTV exceeds the 256 MiB download or decompression limit.")
const errAccountElementBytes = xmltvLimit("Account XMLTV exceeds the 1 MiB per-element limit.")
const errAccountGuidePrograms = xmltvLimit("Account XMLTV exceeds the 1,200,000-programme scan limit.")
const errGuideSelectedBytes = xmltvLimit("Selected XMLTV listings exceed the 64 MiB retention limit.")
const errXMLTVPrograms = xmltvLimit("XMLTV exceeds the 300,000-programme limit.")
const errXMLTVStations = xmltvLimit("XMLTV exceeds the 25,000-station limit.")
const errXMLTVSchedule = xmltvLimit("XMLTV exceeds the 4,096-programme limit for one station.")

const horizon = 8 * 24 * time.Hour

type station struct {
	skippedNotice     bool
	programmesSkipped bool
	namesTruncated    bool
	id                string
	logo              string
	names             []string
	programmes        []Programme
	nextStart         int64 // First valid listing beyond the published window.
}

func (s *station) displayName() string {
	if len(s.names) > 0 {
		return s.names[0]
	}
	return s.id
}
func xmlTime(s string) (int64, bool) {
	parts := strings.Fields(s)
	if len(parts) < 1 || len(parts) > 2 {
		return 0, false
	}
	var layout string
	switch len(parts[0]) {
	case 14:
		layout = "20060102150405"
	case 12:
		layout = "200601021504"
	default:
		return 0, false
	}
	value := parts[0]
	if len(parts) == 2 {
		zone := parts[1]
		// XMLTV defines BST as +0100. Resolve only explicitly recognised
		// named zones: Go otherwise accepts unknown abbreviations as zero.
		switch strings.ToUpper(zone) {
		case "BST":
			zone = "+0100"
		case "UTC", "GMT", "Z":
			zone = "+0000"
		}
		layout += " -0700"
		value += " " + zone
	}
	t, err := time.Parse(layout, value)
	if err != nil {
		return 0, false
	}
	return t.Unix(), true
}
func bounded(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return ""
	}
	return s
}

type episode struct {
	System string `xml:"system,attr"`
	Text   string `xml:",chardata"`
}

func first(ss []string, n int) string {
	for _, s := range ss {
		if v := bounded(s, n); v != "" {
			return v
		}
	}
	return ""
}

func parseXMLTV(r io.Reader, now int64) (map[string]*station, error) {
	return parseSource(r, now, nil)
}

// The optional XMLTV source-data-url / source-info-url identifies a shared
// listings origin even when separate IPTV providers serve mirrors. These
// attributes provide provenance only; they are never fetched.
func parseSource(r io.Reader, now int64, origin *string) (map[string]*station, error) {
	return parseSelectedSource(r, now, origin, nil)
}

type stationSelector func(origin string, s *station) bool

func parseSelectedSource(r io.Reader, now int64, origin *string, selectStation stationSelector) (result map[string]*station, err error) {
	limit := int64(maxGuideBytes)
	scanLimit := 300000
	sizeError, countError := errXMLTVBytes, errXMLTVPrograms
	if selectStation != nil {
		if origin == nil {
			origin = new(string)
		}
		limit = maxAccountGuideBytes
		scanLimit = 1200000
		sizeError, countError = errAccountGuideBytes, errAccountGuidePrograms
	}
	raw := &io.LimitedReader{R: r, N: limit + 1}
	buf := bufio.NewReader(raw)
	magic, _ := buf.Peek(2)
	var stream io.Reader = buf
	if len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, e := gzip.NewReader(buf)
		if e != nil {
			return nil, e
		}
		defer gz.Close()
		stream = gz
	}
	boundedStream := &io.LimitedReader{R: stream, N: limit + 1}
	var element *io.LimitedReader
	var decoded io.Reader = boundedStream
	if selectStation != nil {
		element = &io.LimitedReader{R: boundedStream}
		decoded = element
	}
	defer func() {
		if raw.N == 0 || boundedStream.N == 0 {
			result = nil
			err = sizeError
		} else if element != nil && element.N == 0 {
			result = nil
			err = errAccountElementBytes
		}
	}()
	d := xml.NewDecoder(decoded)
	d.CharsetReader = func(charset string, input io.Reader) (io.Reader, error) {
		switch strings.ToLower(strings.TrimSpace(charset)) {
		case "iso-8859-1", "latin1":
			return charmap.ISO8859_1.NewDecoder().Reader(input), nil
		case "windows-1252":
			return charmap.Windows1252.NewDecoder().Reader(input), nil
		default:
			return nil, errors.New("unsupported XMLTV character encoding")
		}
	}
	out := map[string]*station{}
	get := func(id string) *station {
		if id == "" || len(id) > 256 {
			return nil
		}
		s := out[id]
		if s == nil {
			s = &station{id: id}
			out[id] = s
		}
		return s
	}
	depth := 0
	root := false
	count := 0
	var selectedBytes int64
	var selectedCount int
	// All descriptors stay available for ambiguity checks. A programme before its
	// descriptor keeps the old behaviour, subject to the same retention budget.
	skip := make(map[string]bool)
	end := now + int64(horizon.Seconds())
	var offset int64
	for {
		if element != nil {
			// The decoder may already have buffered bytes from the next tag.
			if d.InputOffset()-offset > maxAccountElementBytes {
				return nil, errAccountElementBytes
			}
			element.N = maxAccountElementBytes
		}
		offset = d.InputOffset()
		t, e := d.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
				return nil, e
			}
			return nil, errors.Join(errGuideParse, e)
		}
		switch tag := t.(type) {
		case xml.StartElement:
			if depth == 0 {
				if root || tag.Name.Local != "tv" {
					return nil, errInvalidGuideResponse
				}
				if origin != nil {
					var data, info string
					for _, attr := range tag.Attr {
						if attr.Name.Space != "" {
							continue
						}
						u, err := url.Parse(attr.Value)
						if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
							continue
						}
						host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
						switch attr.Name.Local {
						case "source-data-url":
							data = host
						case "source-info-url":
							info = host
						}
					}
					if data != "" {
						*origin = data
					} else if info != "" {
						*origin = info
					}
				}
				root = true
				depth++
				continue
			}
			switch tag.Name.Local {
			case "channel":
				var x struct {
					ID    string      `xml:"id,attr"`
					Names []string    `xml:"display-name"`
					Icon  channelIcon `xml:"icon"`
				}
				if e = d.DecodeElement(&x, &tag); e != nil {
					return nil, e
				}
				if st := get(x.ID); st != nil {
					for _, name := range x.Names {
						v := strings.TrimSpace(name)
						if len(v) > 256 {
							st.namesTruncated = true
							continue
						}
						if v == "" || slices.Contains(st.names, v) {
							continue
						}
						if len(st.names) >= 8 {
							st.namesTruncated = true
							continue
						}
						st.names = append(st.names, v)
					}
					if selectStation != nil {
						skip[x.ID] = !selectStation(*origin, st)
						if skip[x.ID] {
							st.programmesSkipped = true
							st.logo = ""
							st.programmes = nil
							st.nextStart = 0
						}
					}
					if !skip[x.ID] && st.logo == "" {
						st.logo = string(x.Icon)
					}
				}
			case "programme":
				count++
				if count > scanLimit {
					return nil, countError
				}
				if selectStation != nil && skip[attribute(tag, "channel")] {
					if e := d.Skip(); e != nil {
						return nil, e
					}
					continue
				}
				var x struct {
					Station      string    `xml:"channel,attr"`
					Start        string    `xml:"start,attr"`
					Stop         string    `xml:"stop,attr"`
					Titles       []string  `xml:"title"`
					Subtitles    []string  `xml:"sub-title"`
					Descriptions []string  `xml:"desc"`
					Episodes     []episode `xml:"episode-num"`
				}
				if e = d.DecodeElement(&x, &tag); e != nil {
					return nil, e
				}
				start, ok := xmlTime(x.Start)
				if !ok || start < now-2*86400 || start > end+2*86400 {
					continue
				}
				stop, hasStop := xmlTime(x.Stop)
				if x.Stop != "" && (!hasStop || stop <= start) {
					continue
				}
				p := Programme{Start: start, Stop: stop, Title: first(x.Titles, 1024), Subtitle: first(x.Subtitles, 1024), Description: first(x.Descriptions, 8192)}
				if p.Title == "" {
					continue
				}
				for _, ep := range x.Episodes {
					if n := bounded(ep.Text, 128); n != "" && (p.Episode == "" || ep.System == "xmltv_ns") {
						p.Episode = n
						p.EpisodeSystem = bounded(ep.System, 64)
					}
				}
				if st := get(x.Station); st != nil {
					if start <= end {
						if selectStation != nil {
							selectedBytes += d.InputOffset() - offset
							selectedCount++
							if selectedBytes > maxGuideBytes {
								return nil, errGuideSelectedBytes
							}
							if selectedCount > 300000 {
								return nil, errXMLTVPrograms
							}
						}
						st.programmes = append(st.programmes, p)
					} else if st.nextStart == 0 || start < st.nextStart {
						st.nextStart = start
					}
				}
			default:
				if e = d.Skip(); e != nil {
					return nil, e
				}
			}
			if len(out) > 25000 {
				return nil, errXMLTVStations
			}
		case xml.EndElement:
			depth--
		}
	}
	if !root || depth != 0 {
		return nil, errInvalidGuideResponse
	}
	for id, s := range out {
		if s.nextStart != 0 && len(s.names) == 0 && len(s.programmes) == 0 {
			delete(out, id)
			continue
		}
		if err := normaliseStation(s, now); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func attribute(tag xml.StartElement, name string) string {
	for _, attr := range tag.Attr {
		if attr.Name.Space == "" && attr.Name.Local == name {
			return attr.Value
		}
	}
	return ""
}

func normaliseStation(s *station, now int64) error {
	count := len(s.programmes)
	s.programmes = cleanProgrammes(s.programmes)
	s.skippedNotice = s.skippedNotice || len(s.programmes) < count

	sort.SliceStable(s.programmes, func(i, j int) bool { return programmeOrder(s.programmes[i], s.programmes[j]) })
	fixed := s.programmes[:0]
	for i := 0; i < len(s.programmes); {
		j := i + 1
		for j < len(s.programmes) && s.programmes[j].Start == s.programmes[i].Start {
			j++
		}
		next := s.nextStart
		if j < len(s.programmes) {
			next = s.programmes[j].Start
		}
		p, ok := stationProgramme(s.programmes[i:j], next)
		i = j
		if !ok || p.Stop <= now || p.Stop <= p.Start || p.Stop-p.Start > 2*86400 {
			continue
		}
		if len(fixed) > 0 && fixed[len(fixed)-1].Stop > p.Start {
			continue
		}
		fixed = append(fixed, p)
	}
	if len(fixed) > 4096 {
		return errXMLTVSchedule
	}
	s.programmes = fixed
	return nil
}

// Repeated XMLTV rows describe a single station's ballot. Keep compatible
// detail, prefer an explicit stop, and abstain when the copies contradict.
func stationProgramme(rows []Programme, next int64) (Programme, bool) {
	p := rows[0]
	if len(rows) > 1 {
		title := norm(p.Title)
		episodes := make(map[string]string)
		for _, row := range rows {
			if norm(row.Title) != title {
				return Programme{}, false
			}
			if row.Stop != 0 {
				if p.Stop != 0 && row.Stop-p.Stop > broadcastTolerance {
					return Programme{}, false
				}
				if p.Stop == 0 {
					p.Stop = row.Stop
				}
			}
			if row.Subtitle != "" {
				if p.Subtitle != "" && norm(p.Subtitle) != norm(row.Subtitle) {
					return Programme{}, false
				}
				if p.Subtitle == "" || row.Subtitle < p.Subtitle {
					p.Subtitle = row.Subtitle
				}
			}
			if row.Episode != "" {
				if old := episodes[row.EpisodeSystem]; old != "" && old != row.Episode {
					return Programme{}, false
				}
				episodes[row.EpisodeSystem] = row.Episode
				if p.Episode == "" || preferredScheme(row.EpisodeSystem, p.EpisodeSystem) {
					p.Episode, p.EpisodeSystem = row.Episode, row.EpisodeSystem
				}
			}
			if len(row.Description) > len(p.Description) || (len(row.Description) == len(p.Description) && row.Description < p.Description) {
				p.Description = row.Description
			}
		}
	}
	if p.Stop == 0 {
		p.Stop = next
	}
	return p, true
}
