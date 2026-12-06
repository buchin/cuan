package server

import (
	"strings"
)

// A reply that carries no application action must not tell the owner that work
// was handed off. Detecting that cannot rely on an exact phrase list: the model
// paraphrases freely ("ane lempar", "tim dev udah mulai", "task-nya masuk
// antrean"). Instead every clause is checked grammatically:
//
//   - it names an actor (first person, or the team/runner/system),
//   - it asserts a completed or ongoing transition (aspect marker, or a passive
//     "sudah/sedang di-..." form), and
//   - it names an achievement predicate (delegate, create, start, execute, ...),
//   - while not being a question, a negation, a plan, or a possibility.
//
// The word sets are closed grammatical classes (pronouns, aspect markers,
// negation, question words) plus a short list of achievement verbs and work
// objects; never whole sentences, so a new paraphrase of the same claim is
// still caught.

var claimSubjects = []string{
	"ane", "saya", "aku", "gue", "gw", "kami", "kita",
	"tim", "developer", "dev", "runner", "sistem", "engineer",
	"i", "we", "my team", "the team",
}

// claimAspectMarkers assert that a transition already happened or is underway.
// "sekarang"/"langsung" count because "ane lempar sekarang" is a claim, not a
// plan.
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

// claimWorkObjects keep a bare verb from firing on ordinary activity ("ane cek
// dulu"): the clause must also be about work, a task, or the people doing it.
var claimWorkObjects = []string{
	"task", "tugas", "pekerjaan", "tim dev", "tim", "developer", "dev",
	"runner", "antrean", "antrian", "queue", "branch", "commit", "push",
	"deploy", "rilis", "release", "pr", "pull request", "work",
}

// Completion statements ("task telah selesai dikerjakan") are not handoff
// claims; the invariant is about work that was said to be delegated/started.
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

// claimsTaskDelegatedWithoutAction reports whether reply asserts, in any
// wording, that the assistant or its team already delegated/started work.
func claimsTaskDelegatedWithoutAction(reply string) bool {
	for _, clause := range splitClaimClauses(strings.ToLower(reply)) {
		if claimClause(clause) {
			return true
		}
	}
	return false
}

func splitClaimClauses(reply string) []string {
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
		// A question inside a sentence ("... kan?") is split by '?' above, so
		// the following fragment keeps its own evaluation.
		clauses = append(clauses, strings.TrimSpace(clause))
		// "ane lempar ke tim, dan task-nya langsung dibuat" carries two
		// assertions; evaluate the conjunction members separately.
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
	// With an actor: an aspect marker ("ane udah lempar") or a work object
	// ("ane lempar ke tim dev") makes it a claim. Without an actor, only a
	// complete transition statement counts ("task-nya sudah masuk queue"),
	// never plain narration about an old task.
	if hasActor {
		return hasAspect || hasWorkObject
	}
	return hasAspect && hasWorkObject
}

// containsPassiveForm matches the Indonesian passive marker "di-" attached to a
// word, as in "didelegasikan" or "dibuatkan".
func containsPassiveForm(clause string) bool {
	for _, field := range strings.Fields(clause) {
		word := strings.Trim(field, `.,!?;:"'()`)
		if strings.HasPrefix(word, "di") && len(word) > 4 {
			return true
		}
	}
	return false
}

// containsAnyWord matches whole words for single-token candidates so "mau"
// does not match "maunya" style substrings inside unrelated words, while
// multi-word candidates are plain substrings.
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
