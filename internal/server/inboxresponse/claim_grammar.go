package inboxresponse

import "strings"

var claimSubjects = []string{
	"ane", "saya", "aku", "gue", "gw", "kami", "kita",
	"tim", "developer", "dev", "runner", "sistem", "engineer",
	"i", "we", "my team", "the team",
}

var claimAspectMarkers = []string{
	"sudah", "udah", "telah", "lagi", "sedang", "langsung", "sekarang",
	"tadi", "barusan", "baru saja", "baru aja", "berhasil", "selesai",
	"kelar", "beres", "mulai", "masuk antrean", "masuk antrian", "antre",
	"dikerjakan", "dijalankan", "dilempar", "diproses", "dibuat", "dibikinin",
	"queued", "running", "delegated", "assigned", "in progress",
	"i have", "i am", "we have", "we are", "already", "just", "now",
}

var claimAchievementVerbs = []string{
	"lempar", "melempar", "dilempar", "serah", "diserahkan", "serahkan",
	"delegasi", "delegasikan", "didelegasikan", "delegate", "delegated",
	"buat", "dibuat", "bikin", "dibikin", "buatkan", "bikinin",
	"eksekusi", "dieksekusi", "execute", "mulai", "dimulai", "start", "started",
	"jalankan", "dijalankan", "kerjakan", "dikerjakan", "run", "running",
	"assign", "assigned", "diassign", "kirim", "dikirim", "push", "dipush",
	"masuk", "antre", "antrian", "queue", "queued",
	"create", "created", "creating", "launch", "launched",
}

var claimWorkObjects = []string{
	"task", "tugas", "pekerjaan", "tim dev", "tim", "developer", "dev",
	"runner", "antrean", "antrian", "queue", "branch", "commit", "push",
	"deploy", "rilis", "release", "pr", "pull request", "work",
}

var claimCompletionMarkers = []string{
	"selesai", "kelar", "beres", "done", "completed", "finished", "resolved",
}

var claimNegations = []string{
	"belum", "tidak", "nggak", "enggak", "gak", "ga", "bukan", "tanpa",
	"jangan", "batal", "gagal", "tidak akan", "not", "never", "didn't",
	"don't", "won't", "can't", "cannot", "no task",
}

var claimHypotheticals = []string{
	"akan", "bakal", "mau", "bisa", "boleh", "perlu", "harus",
	"kalau", "kalo", "jika", "seandainya", "rencana", "nanti",
	"apakah", "mungkin", "should", "could", "would", "will",
	"can", "may", "if", "plan", "want", "need", "let me",
}

// ClaimsTaskDelegatedWithoutAction reports whether reply asserts, in any
// wording, that the assistant or its team already delegated or started work.
func ClaimsTaskDelegatedWithoutAction(reply string) bool {
	for _, clause := range SplitClaimClauses(strings.ToLower(reply)) {
		if claimClause(clause) {
			return true
		}
	}
	return false
}

// SplitClaimClauses splits a lowercased reply into grammatical clauses.
func SplitClaimClauses(reply string) []string {
	for _, expansion := range [][2]string{
		{"i'm", "i am"}, {"i've", "i have"}, {"we're", "we are"}, {"we've", "we have"},
	} {
		reply = strings.ReplaceAll(reply, expansion[0], expansion[1])
	}
	splitter := func(r rune) bool {
		switch r {
		case '.', '!', ';', '\n', ':', '?':
			return true
		}
		return false
	}
	raw := strings.FieldsFunc(reply, splitter)
	clauses := make([]string, 0, len(raw)*2)
	for _, clause := range raw {
		clauses = append(clauses, strings.TrimSpace(clause))
		for _, part := range strings.Split(clause, ", dan ") {
			for _, sub := range strings.Split(part, " dan ") {
				clauses = append(clauses, strings.TrimSpace(sub))
			}
		}
	}
	return clauses
}

func claimClause(clause string) bool {
	if clause == "" {
		return false
	}
	if containsAnyWord(clause, claimNegations) || containsAnyWord(clause, claimHypotheticals) {
		return false
	}
	if containsAnyWord(clause, claimCompletionMarkers) {
		return false
	}
	hasActor := containsAnyWord(clause, claimSubjects) || containsPassiveForm(clause)
	hasAspect := containsAnyWord(clause, claimAspectMarkers)
	hasAchievement := containsAnyWord(clause, claimAchievementVerbs)
	hasWorkObject := containsAnyWord(clause, claimWorkObjects)
	if !hasAchievement {
		return false
	}
	if hasActor {
		return hasAspect || hasWorkObject
	}
	return hasAspect && hasWorkObject
}

func containsPassiveForm(clause string) bool {
	for _, field := range strings.Fields(clause) {
		word := strings.Trim(field, `.,!?;:"'()`)
		if strings.HasPrefix(word, "di") && len(word) > 4 {
			return true
		}
	}
	return false
}

func containsAnyWord(text string, candidates []string) bool {
	words := strings.FieldsFunc(text, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	wordSet := make(map[string]struct{}, len(words))
	for _, word := range words {
		wordSet[strings.Trim(word, `.,!?;:"'()`)] = struct{}{}
	}
	for _, candidate := range candidates {
		if strings.ContainsRune(candidate, ' ') {
			if strings.Contains(text, candidate) {
				return true
			}
			continue
		}
		if _, ok := wordSet[candidate]; ok {
			return true
		}
	}
	return false
}
