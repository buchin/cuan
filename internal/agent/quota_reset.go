package agent

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	resetsInRegex      = regexp.MustCompile(`(?i)resets\s+in\s+([0-9a-zA-Z\s]+?)(?:[.,;\n\r()]|\z)`)
	resetsAtRegex      = regexp.MustCompile(`(?is)(?:try\s+again|resets)\s+(?:at|on)\s+([0-9a-zA-Z,:\/\-\s]+?)(?:[.;\n\r()]|\z)`)
	ordinalDayRegex    = regexp.MustCompile(`(?i)\b(\d{1,2})(?:st|nd|rd|th)\b`)
	multiSpaceRegex    = regexp.MustCompile(`\s+`)
	daysRegex          = regexp.MustCompile(`(?i)(\d+)\s*d`)
	hoursRegex         = regexp.MustCompile(`(?i)(\d+)\s*h`)
	minsRegex          = regexp.MustCompile(`(?i)(\d+)\s*m`)
	secsRegex          = regexp.MustCompile(`(?i)(\d+)\s*s`)
	absResetDateLayout = []string{
		"Jan 2, 2006 3:04 PM",
		"Jan 2 2006 3:04 PM",
		"January 2, 2006 3:04 PM",
		"January 2 2006 3:04 PM",
		"Jan 2, 2006 15:04",
		"Jan 2 2006 15:04",
		"Jan 2, 2006 3:04 PM MST",
		"Jan 2 2006 3:04 PM MST",
		"2006-01-02 15:04",
		"2006-01-02 15:04 MST",
	}
	absResetMonthDayLayout = []string{
		"Jan 2 3:04 PM",
		"January 2 3:04 PM",
		"Jan 2 15:04",
	}
)

// ParseProviderQuotaResetDuration parses reset time phrases like "Resets in 40h56m3s", "Resets in 63h.", "Resets in 2d5h"
// as well as absolute reset timestamps like "try again at Dec 19th, 2026 2:00 PM."
// from error output and returns the parsed duration, formatted string representation, and whether parsing succeeded.
func ParseProviderQuotaResetDuration(raw string) (time.Duration, string, bool) {
	return parseProviderQuotaResetDurationAt(raw, time.Now())
}

func parseProviderQuotaResetDurationAt(raw string, now time.Time) (time.Duration, string, bool) {
	if dur, str, ok := parseRelativeQuotaReset(raw); ok {
		return dur, str, true
	}
	return parseAbsoluteQuotaResetAt(raw, now)
}

func parseRelativeQuotaReset(raw string) (time.Duration, string, bool) {
	match := resetsInRegex.FindStringSubmatch(raw)
	if len(match) < 2 {
		return 0, "", false
	}
	s := strings.TrimSpace(match[1])
	if s == "" {
		return 0, "", false
	}
	var totalSeconds int64
	hasComponent := false

	if m := daysRegex.FindStringSubmatch(s); len(m) > 1 {
		if d, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			totalSeconds += d * 86400
			hasComponent = true
		}
	}
	if m := hoursRegex.FindStringSubmatch(s); len(m) > 1 {
		if h, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			totalSeconds += h * 3600
			hasComponent = true
		}
	}
	if m := minsRegex.FindStringSubmatch(s); len(m) > 1 {
		if mins, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			totalSeconds += mins * 60
			hasComponent = true
		}
	}
	if m := secsRegex.FindStringSubmatch(s); len(m) > 1 {
		if secs, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			totalSeconds += secs
			hasComponent = true
		}
	}
	if !hasComponent || totalSeconds <= 0 {
		return 0, "", false
	}
	dur := time.Duration(totalSeconds) * time.Second
	return dur, s, true
}

func parseAbsoluteQuotaResetAt(raw string, now time.Time) (time.Duration, string, bool) {
	for _, match := range resetsAtRegex.FindAllStringSubmatch(raw, -1) {
		if len(match) < 2 {
			continue
		}
		candidate := strings.TrimSpace(match[1])
		candidate = ordinalDayRegex.ReplaceAllString(candidate, "$1")
		candidate = strings.ReplaceAll(candidate, " at ", " ")
		candidate = strings.ReplaceAll(candidate, ", ", " ")
		candidate = multiSpaceRegex.ReplaceAllString(candidate, " ")
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		loc := now.Location()
		if loc == nil {
			loc = time.UTC
		}
		for _, layout := range absResetDateLayout {
			if target, err := time.ParseInLocation(layout, candidate, loc); err == nil {
				if dur := target.Sub(now); dur > 0 {
					return dur, formatResetDuration(dur), true
				}
			}
		}
		for _, layout := range absResetMonthDayLayout {
			if parsed, err := time.ParseInLocation(layout, candidate, loc); err == nil {
				target := time.Date(now.Year(), parsed.Month(), parsed.Day(), parsed.Hour(), parsed.Minute(), 0, 0, loc)
				if !target.After(now) {
					target = target.AddDate(1, 0, 0)
				}
				if dur := target.Sub(now); dur > 0 {
					return dur, formatResetDuration(dur), true
				}
			}
		}
	}
	return 0, "", false
}

func formatResetDuration(dur time.Duration) string {
	totalSeconds := int64(dur.Seconds())
	if totalSeconds <= 0 {
		return ""
	}
	days := totalSeconds / 86400
	rem := totalSeconds % 86400
	hours := rem / 3600
	rem %= 3600
	mins := rem / 60
	secs := rem % 60
	var b strings.Builder
	if days > 0 {
		fmt.Fprintf(&b, "%dd", days)
	}
	if hours > 0 {
		fmt.Fprintf(&b, "%dh", hours)
	}
	if mins > 0 {
		fmt.Fprintf(&b, "%dm", mins)
	}
	if secs > 0 && days == 0 && hours == 0 {
		fmt.Fprintf(&b, "%ds", secs)
	}
	if b.Len() == 0 {
		return "1m"
	}
	return b.String()
}

// quotaAccountBackoff is the shortest limit that is treated as account-wide.
// A provider resets a single model (or one usage bucket) in hours, so a limit
// measured in days is the plan itself: weekly/monthly quotas apply to every
// model, and retrying a fallback model just repeats the same refusal. Anything
// shorter stays model-scoped, otherwise one busy model benches an account that
// can still serve its other models.
const quotaAccountBackoff = 24 * time.Hour

// QuotaBacksOffAccount reports whether a usage-limit duration should bench the
// whole AI account instead of only the model that reported it.
func QuotaBacksOffAccount(d time.Duration) bool {
	return d >= quotaAccountBackoff
}
