package guide

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
)

// Require a complete account-status sentence and an instruction. Words such as
// "expired", "renewal", or even "Subscription Expired" can be genuine titles.
var renewalNotice = regexp.MustCompile(`^(your (iptv )?)?(subscription|account|trial) (has |is )?expired (please )?(renew( (it|now|your (subscription|account)))?|contact your (provider|reseller|administrator)( to renew)?)$`)

func guideNotice(title string) bool {
	key := strings.Join(strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
	switch key {
	case "no epg", "no epg data", "no epg data available", "no epg information", "no epg information available", "epg not available", "epg unavailable",
		"no programme information available", "no program information available", "no programming information available", "no guide data available",
		"programme information unavailable", "program information unavailable", "channel no longer available":
		return true
	}
	return renewalNotice.MatchString(key)
}

// Some genuine works are called "To Be Announced". Only withhold that
// title when the provider explicitly describes an unannounced slot.
func programmeNotice(p Programme) bool {
	if guideNotice(p.Title) {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(p.Title), "To Be Announced") &&
		strings.EqualFold(strings.TrimRight(strings.TrimSpace(p.Description), "."), "Programming to be announced") &&
		p.Subtitle == "" && p.Episode == ""
}

const noticeReason = "The guide supplied an account notice or a missing-data message in place of a programme."

// Some guides append superscript airing flags to the title. Plain words such
// as "Live" in "Saturday Night Live" are part of the programme name.
func programmeTitle(title string) string {
	end := strings.TrimRightFunc(title, unicode.IsSpace)
	for {
		prefix, ok := strings.CutSuffix(end, "ᴺᵉʷ")
		if !ok {
			prefix, ok = strings.CutSuffix(end, "ᴸᶦᵛᵉ")
		}
		if !ok {
			return title
		}
		base := strings.TrimRightFunc(prefix, unicode.IsSpace)
		if base == "" || base == prefix {
			return title
		}
		title, end = base, base
	}
}

func cleanProgrammes(rows []Programme) []Programme {
	valid := rows[:0]
	for _, p := range rows {
		p.Title = programmeTitle(p.Title)
		if !programmeNotice(p) {
			valid = append(valid, p)
		}
	}
	clear(rows[len(valid):])
	return valid
}

// Apply the same rules when serving schedules saved by older releases.
func (s *snapshot) UnmarshalJSON(raw []byte) error {
	type stored snapshot
	var data stored
	if err := json.Unmarshal(raw, &data); err != nil {
		return err
	}
	count := len(data.Schedule)
	data.Schedule = cleanProgrammes(data.Schedule)
	if count != 0 && len(data.Schedule) == 0 {
		data.Conflict = false
		data.LastSuccess = 0
		data.Reason = noticeReason
	}
	for i := range data.Candidates {
		data.Candidates[i] = cleanCandidate(data.Candidates[i])
	}
	*s = snapshot(data)
	return nil
}

func cleanCandidate(c Candidate) Candidate {
	c.Now = cleanSample(c.Now)
	c.Next = cleanSample(c.Next)
	return c
}

func cleanSample(p *Programme) *Programme {
	if p == nil {
		return nil
	}
	if title := programmeTitle(p.Title); title != p.Title {
		row := *p
		row.Title = title
		p = &row
	}
	if programmeNotice(*p) {
		return nil
	}
	return p
}
