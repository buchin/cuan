package server

import "testing"

// The no-claim-without-task invariant must not depend on an exact phrase list.
// These cases include the historical leak wording and paraphrases the old list
// never contained.
func TestClaimsTaskDelegatedWithoutActionCatchesParaphrases(t *testing.T) {
	claims := []string{
		// Historical leak and the old phrase list.
		"Siap, ane lempar ke tim dev sekarang…",
		"Siap, ane udah lempar ke tim dev",
		"Sudah saya delegasikan ke tim",
		"I've delegated this to the team",
		"I'm creating the task now",
		// Paraphrases outside the old list.
		"Oke, tim dev udah mulai ngerjain ya",
		"Oke, aku langsung eksekusi sekarang",
		"Aku buatkan task-nya sekarang",
		"Task-nya lagi dibuat sama tim",
		"Pekerjaan sudah didelegasikan ke runner",
		"Runner sudah masuk antrean mengerjakan task ini",
		"Saya kirim ke tim developer sekarang",
		"We have assigned this to the team",
		"Tenang, task-nya sudah masuk queue",
		"Tim mulai mengerjakan sekarang",
	}
	for _, reply := range claims {
		if !claimsTaskDelegatedWithoutAction(reply) {
			t.Errorf("claim not detected: %q", reply)
		}
	}
}

// Ordinary discussion, questions, negations and plans must never be rewritten
// into a failure message.
func TestClaimsTaskDelegatedWithoutActionKeepsOrdinaryReplies(t *testing.T) {
	ordinary := []string{
		"Ane cek dulu kodenya ya",
		"Ane rasa ini bukan masalahnya",
		"Mau ane langsung buatkan task?",
		"Kalau setuju, ane buat task-nya",
		"Ane belum lempar ke tim",
		"Task sebelumnya sudah selesai kok",
		"Runner sekarang idle",
		"Ini penjelasan singkat kenapa dropdown itu dipindah",
		"Ane bisa delegasikan ini ke tim dev kalau ente mau",
		"Tim dev nanti mengerjakan setelah task lain selesai",
		"What would you like me to do next?",
		"Here is the plan: first check the filter, then remove it.",
		"Belum ada task yang dibuat dari pesan ini.",
	}
	for _, reply := range ordinary {
		if claimsTaskDelegatedWithoutAction(reply) {
			t.Errorf("ordinary reply flagged as a delegation claim: %q", reply)
		}
	}
}

func TestSplitClaimClausesIsolatesAssertions(t *testing.T) {
	clauses := splitClaimClauses("Oke. Ane lempar ke tim, dan task-nya langsung dibuat.\nMau lanjut?")
	found := false
	for _, clause := range clauses {
		if clause == "task-nya langsung dibuat" {
			found = true
		}
	}
	if !found {
		t.Fatalf("conjunction members must be evaluated separately, got %v", clauses)
	}
}
