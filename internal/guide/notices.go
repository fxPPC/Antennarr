package guide

import (
	"encoding/json"
	"regexp"
	"slices"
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
		"programme information unavailable", "program information unavailable":
		return true
	}
	return renewalNotice.MatchString(key)
}

const noticeReason = "The guide supplied an account notice or a missing-data message in place of a programme."

// Filter pre-beta schedules immediately, including any previously confirmed
// placeholder. Cached majority votes do not turn a billing notice into a show.
func (s *snapshot) UnmarshalJSON(raw []byte) error {
	type stored snapshot
	var data stored
	if err := json.Unmarshal(raw, &data); err != nil {
		return err
	}
	count := len(data.Schedule)
	data.Schedule = slices.DeleteFunc(data.Schedule, func(p Programme) bool { return guideNotice(p.Title) })
	if count != 0 && len(data.Schedule) == 0 {
		data.Conflict = false
		data.LastSuccess = 0
		data.Reason = noticeReason
	}
	for i := range data.Candidates {
		data.Candidates[i] = removeCandidateNotices(data.Candidates[i])
	}
	*s = snapshot(data)
	return nil
}

func removeCandidateNotices(c Candidate) Candidate {
	if c.Now != nil && guideNotice(c.Now.Title) {
		c.Now = nil
	}
	if c.Next != nil && guideNotice(c.Next.Title) {
		c.Next = nil
	}
	return c
}
