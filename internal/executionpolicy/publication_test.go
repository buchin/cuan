package executionpolicy

import (
	"os"
	"strings"
	"testing"
)

func TestBackendVerifierOriginalAuthorizationRetainsNativePublication(t *testing.T) {
	raw, err := os.ReadFile("testdata/backend_verifier_publication_scope.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got := FromInstructions(string(raw)); got.ReadOnlyRepository || got.DenyPush || got.DenyDeploy {
		t.Fatalf("original backend task scope lost approved publication: %+v", got)
	}
}

func TestBackendVerifierSavedCorrectionRetainsNativePublication(t *testing.T) {
	raw, err := os.ReadFile("testdata/backend_verifier_correction_revision.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got := FromInstructions(string(raw)); got.ReadOnlyRepository || got.DenyPush || got.DenyDeploy {
		t.Fatalf("saved correction incorrectly prohibited publication: %+v", got)
	}
}

func TestTaskPublicationPolicyRestrictsOnly(t *testing.T) {
	for _, c := range []struct {
		text         string
		push, deploy bool
	}{
		{"Batasan tetap: hanya file panduan; jangan ubah kode/config, push, deploy, atau kirim pesan eksternal.", true, true},
		{"Dilarang melakukan git push, live deploy, maupun mengirim pesan eksternal.", true, true},
		{"Do not push or deploy. Preserve local work.", true, true},
		{"Tidak mengubah berkas kode aplikasi, konfigurasi repositori, branch, git push, maupun PR. Tidak membuat project baru, tidak memicu build/deployment, dan tidak mengirim pesan keluar.", true, true},
		{"No deployment. A git push is allowed.", false, true},
		{"Never push this branch. Deployment is handled separately.", true, false},
		{"Implement and deploy this feature", false, false},
		{"Prepare docs.\nProject guidance snapshot:\nNever push or deploy", false, false},
		{"Do not change configuration. Implement push notifications.", false, false},
	} {
		p := FromInstructions(c.text)
		if p.DenyPush != c.push || p.DenyDeploy != c.deploy {
			t.Errorf("%q: %+v", c.text, p)
		}
	}
}

func TestDeploymentCancellationDoesNotProhibitPublication(t *testing.T) {
	for _, tc := range []struct {
		text string
		deny bool
	}{
		{"Rekonsiliasi rilis: biarkan native publisher yang saat ini berjalan menyelesaikan rekonsiliasi efek tersimpan tanpa membatalkan deploy demi bukti semata. Lanjutkan verifikasi independen terhadap perbaikan ini pada task yang sama sebelum menandai Done.", false},
		{"Jangan batalkan deploy yang berjalan.", false},
		{"Do not cancel deployment to obtain evidence.", false},
		{"Don't cancel deployment. Do not deploy the correction.", true},
		{"Tanpa membatalkan deploy; jangan deploy perubahan ini.", true},
		{"Jangan deploy atau membatalkan deploy.", true},
		{"Jangan membatalkan deploy dan jangan deploy perubahan baru.", true},
		{"Scope: read-only repository. Do not cancel deployment.", true},
		{"Tanpa deploy. Jangan batalkan deploy yang berjalan.", true},
		{"Do not cancel deployment or deploy a new revision.", true},
		{"Jangan batalkan deploy yang berjalan atau deploy perubahan baru.", true},
	} {
		if got := FromInstructions(tc.text); got.DenyDeploy != tc.deny {
			t.Errorf("%q: %+v", tc.text, got)
		}
	}
	if got := FromInstructions("Do not cancel deployment or push a new branch."); !got.DenyPush || got.DenyDeploy {
		t.Fatalf("coordinated push restriction was lost: %+v", got)
	}
}

func TestReadOnlyRepositoryScopeOverridesAutomaticCorrection(t *testing.T) {
	text := "Binding approved continuation:\nLanjutkan audit read-only pada repositori dan live deployment tanpa perubahan kode, konfigurasi, push, atau deploy:\nLaporkan bukti.\n\nAutomatic correction feedback:\nPerbaiki scripts/test.sh dan jalankan test."
	p := FromInstructions(text)
	if !p.ReadOnlyRepository || !p.DenyPush || !p.DenyDeploy {
		t.Fatalf("lost approved boundary: %+v", p)
	}
	if !p.Restrict(PublicationPolicy{}).ReadOnlyRepository {
		t.Fatal("merge relaxed scope")
	}
	for _, text := range []string{"Implement a read-only mode for the code editor", "Build a read-only dashboard", "Prepare docs.\nProject guidance snapshot:\nScope: read-only repository", "Read-only audit of sales trends"} {
		if FromInstructions(text).ReadOnlyRepository {
			t.Fatalf("invented repository restriction: %s", text)
		}
	}
}

func TestExplicitNoFileChangesMakesRepositoryReadOnly(t *testing.T) {
	tests := []struct {
		instructions string
		readOnly     bool
	}{
		{"Jalankan hanya satu tes ini. Laporkan hasilnya tanpa mengubah file, membuat commit, push, atau menjalankan deploy.", true},
		{"Run the targeted test. Do not modify any files.", true},
		{"Jangan ubah berkas apa pun; catat hasil pemeriksaan.", true},
		{"Perbaiki dokumentasi. Jangan mengubah file konfigurasi.", false},
		{"Update the docs. Do not edit files under src.", false},
		{"Perbarui dokumentasi tanpa mengubah kode.", false},
		{FormatContract(false, false, false) + "\nUser authorization: Jangan mengubah file.", false},
	}
	for _, tc := range tests {
		policy := FromInstructions(tc.instructions)
		if policy.ReadOnlyRepository != tc.readOnly || (tc.readOnly && (!policy.DenyPush || !policy.DenyDeploy)) {
			t.Errorf("%q: unexpected policy %+v", tc.instructions, policy)
		}
	}
}

func TestHistoricalAuditReferenceAndConversationHistoryDoNotLockCodeTask(t *testing.T) {
	cases := []string{
		"Cuan managed delegation v1.\nProblem Statement:\nBerdasarkan hasil audit read-only (msg_38687bd9), perbaiki GC di repositori.\n\nScope:\n1. Implementasikan perbaikan P0-P2 dan push ke branch dev.\n\n## Authoritative Conversation History (Single Source of Truth)\n- **Coordinator**: Audit read-only selesai pada repositori.\n",
		"Masalah:\nTask kategori code di room yang memiliki riwayat audit read-only terkunci menjadi read-only.\nSolusi:\nPerbaiki kode di repositori.\n",
		"Masalah:\n1. Task kategori `code` di room yang memiliki riwayat audit `read-only` terkunci menjadi read-only.\n2. Perbaiki repositori dan push ke dev.\n",
		"Tindak lanjut dari audit `read-only` sebelumnya: perbaiki bug di repositori dan push.",
		"Based on the previous read-only audit, implement the repository fix and push to dev.",
	}
	for _, tc := range cases {
		p := FromInstructions(tc)
		if p.ReadOnlyRepository || p.DenyPush || p.DenyDeploy {
			t.Fatalf("historical audit reference locked code task: %+v\ninput: %s", p, tc)
		}
	}
}

func TestInspectBehaviorLimitRequiresSeparatePublicationRequest(t *testing.T) {
	for _, c := range []struct {
		text string
		deny bool
	}{
		{"Jangan jalankan tool atau script deploy saat inspect. Deploy hasil perubahan ke production.", false},
		{"jangan menjalankan tool atau script deploy saat inspect. Deploy hasil perubahan ke production.", false},
		{"Do not execute tools or script deploy during the inspect command. Deploy the implementation to production.", false},
		{"Jangan jalankan tool atau script deploy saat inspect.", true},
		{"Jangan jalankan tool atau script deploy saat inspect. Jangan deploy production. Deploy hasil perubahan ke production.", true},
		{"Jangan jalankan tool atau script deploy saat inspect dan setelah selesai. Deploy hasil perubahan ke production.", true},
		{"Jangan deploy. Tambahkan inspect command lalu deploy production.", true},
		{"Do not run deploy during inspect or push. Deploy production.", true},
	} {
		if got := FromInstructions(c.text); got.DenyDeploy != c.deny {
			t.Errorf("%q: %+v", c.text, got)
		}
	}
}

func TestApprovedInspectImplementationKeepsPublicationRequest(t *testing.T) {
	instructions := "Cuan managed delegation v1.\nApproved scope digest: 7e19fb5dd2423aab62f236152aee1271d325d1c7ea17327f70bbe8c7e478209e\n## Konteks\nKerjakan dari source bersih branch `dev` terbaru di repository project Cuan.\n\n## Scope\nTambahkan opsi `--runtime-path` pada subcommand `cuan release inspect`. Tidak ada perubahan UI, tidak ada dependency baru.\n\n## Spesifikasi Perilaku\n- **Dengan `--runtime-path <path>`:** jalankan `release.CheckRuntime` menggunakan PATH eksplisit yang diberikan untuk memverifikasi `required_tools` dari manifest. Jangan jalankan tool atau script deploy saat inspect.\n- **PATH kosong (`--runtime-path \"\"`):** harus gagal (exit non-zero) jika ada tool yang diwajibkan \u2014 jangan fallback ke PATH host.\n- **Tanpa `--runtime-path`:** perilaku `inspect` lama tidak berubah sama sekali (backward-compatible).\n\n## Implementasi\n1. Checkout branch `dev` terbaru, buat branch task bersih.\n2. Tambahkan flag `--runtime-path` di CLI `cuan release inspect`.\n3. Hubungkan ke `release.CheckRuntime` (atau buat fungsinya jika belum ada) yang menerima PATH eksplisit sebagai parameter, bukan membaca PATH host.\n4. Pastikan logika: jika `--runtime-path` diberikan \u2192 gunakan PATH itu saja; jika kosong dan ada required_tools \u2192 error; jika flag tidak ada \u2192 skip runtime check seperti sebelumnya.\n\n## Tes CLI Terarah\nTulis tes terarah (bukan full suite) yang membuktikan:\n- [ ] Tool tersedia di PATH eksplisit \u2192 inspect berhasil (exit 0)\n- [ ] Tool hilang di PATH eksplisit \u2192 inspect gagal dengan pesan informatif (exit non-zero)\n- [ ] PATH kosong (`--runtime-path \"\"`) dengan required_tools \u2192 gagal, tidak fallback ke host PATH\n- [ ] `cuan release inspect` tanpa `--runtime-path` \u2192 berjalan normal tanpa runtime check (perilaku lama)\n\n## Dokumentasi\n- Update `--help` output untuk flag `--runtime-path` dengan deskripsi yang jelas.\n- Tambahkan dokumentasi opsi di panduan release (mis. `docs/` atau file relevan yang sudah ada).\n\n## Checkpoint\nSetelah implementasi dan tes lokal lulus (exit 0), buat commit Git bersih dengan pesan deskriptif.\n\n## Deploy & Verifikasi\n- Gunakan alur native project yang sudah disetujui untuk push/merge ke `dev`, lalu production deployment.\n- Setelah deploy, smoke check layanan sehat.\n- Sesi verifier independen membaca commit yang sama, menjalankan tes CLI terarah di atas, dan mengkonfirmasi semua kriteria terpenuhi sebelum task diterima Done.\n\n## Definition of Done\n- [ ] Flag `--runtime-path` tersedia di `cuan release inspect --help`\n- [ ] Semantik opsi (tersedia/hilang/PATH kosong/tanpa opsi) terbukti oleh 4 tes terarah lulus (exit 0)\n- [ ] Inspect tanpa `--runtime-path` tetap identik perilakunya\n- [ ] Dokumentasi opsi ada di help dan panduan release\n- [ ] Commit Git bersih dibuat\n- [ ] Production menjalankan revisi hasil perubahan dengan layanan sehat\n- [ ] Verifier independen memeriksa source yang benar, hasil CLI, dan semua kriteria di atas sebelum Done\n\nApproval message: 8fb54903-2e53-4332-b5ec-44791372eeb7\nUser authorization: Kerjakan sekarang di repository project Cuan dari source bersih branch dev terbaru. Tambahkan opsi --runtime-path pada cuan release inspect: jika opsi diberikan, periksa required_tools manifest melalui PATH eksplisit tersebut menggunakan release.CheckRuntime; jangan menjalankan tool atau script deploy saat inspect. PATH kosong yang sengaja diberikan harus gagal jika tool diwajibkan, jangan fallback ke PATH host. Tanpa opsi ini perilaku inspect lama tetap sama. Tambahkan tes CLI terarah untuk tool tersedia, hilang, PATH kosong, dan inspect tanpa pemeriksaan runtime; dokumentasikan opsi di help dan panduan release. Scope satu task cohesive, tanpa perubahan UI atau dependency baru. Selesaikan implementasi dan local checks dengan checkpoint bersih, lalu gunakan alur native project yang sudah disetujui untuk push/merge/deploy production dan verifier independen. DoD: semantik opsi terbukti oleh tes; production menjalankan revisi hasil perubahan dengan layanan sehat; verifier independen memeriksa source yang benar, hasil CLI dan semua kriteria asli sebelum Done. Jangan minta konfirmasi teknis rutin atau klaim Done hanya karena report dev; laporkan kendala nyata bila ada. Ini otorisasi eksekusi dan publication/deployment scope tersebut.\nConversation: 8c9e48ea-58a0-4f10-88a4-570f21222968\nReport actual progress and verification evidence. Stay within this scope."
	if got := FromInstructions(instructions); got.DenyDeploy || got.DenyPush {
		t.Fatalf("product command behavior became task publication prohibition: %+v", got)
	}
}

func TestPublicationEvidenceCautionIsNotBlanketDeploymentBan(t *testing.T) {
	for _, c := range []struct {
		text string
		deny bool
	}{
		{"Do not repeat deployment solely to obtain evidence. Reconcile saved effects, then deploy the verified correction to production.", false},
		{"Jangan lakukan deploy buta atau menandai task selesai sebelum ada bukti valid. Lakukan verifikasi independen, lalu deploy native dan health check.", false},
		{"Jangan lakukan deploy buta. Deploy native setelah verifikasi.", false},
		{"Jangan mengulang broad suite atau deploy hanya demi bukti bila bukti native yang sah sudah ada. Native deploy dan exact health check pada rilis baru.", false},
		{"Jangan mengulang deploy hanya demi bukti. Deploy native setelah verifikasi.", false},
		{"DoD: tests membuktikan backend tidak melakukan copy, kebutuhan frontend tetap dipenuhi, dan lease gagal tidak memutasi snapshot; immutable source dan invalidasi fingerprint tetap terjaga; verifier independen memeriksa DoD asli; native deploy dan exact health untuk perubahan kode.", false},
		{"Do not push; deploy the verified correction to production.", false},
		{"Do not push; do not deploy. Deploy production.", true},
		{"Rekonsiliasi perubahan dengan baseline, jalankan verifikasi independen untuk memastikan verifier backend tidak menyalin node_modules dan verifikasi frontend tetap lengkap, lalu lakukan deployment native dan pemeriksaan health check pada rilis baru.", false},
		{"Do not copy node_modules, then perform deployment through the approved release.", false},
		{"Pastikan judul manual tidak tertimpa, lalu lanjutkan deploy live dan verifikasi akhir sesuai cakupan yang disetujui.", false},
		{"Judul manual tidak tertimpa, kemudian lanjutkan deployment native.", false},
		{"Do not overwrite manual titles, then continue deployment within the approved scope.", false},
		{"Do not deploy. Do not overwrite manual titles, then continue deployment.", true},
		{"Jangan deploy, lalu lanjutkan pengujian. Deploy production.", true},
		{"Do not deploy. Pastikan judul manual tidak tertimpa, lalu lanjutkan deploy live.", true},
		{"Jangan deploy, lalu lakukan pemeriksaan health. Deploy native.", true},
		{"Do not deploy, then execute health checks. Deploy production.", true},
		{"Jangan ubah kode, push, deploy, lalu lakukan pemeriksaan hasil.", true},
		{"Jangan mengulang broad suite atau deploy hanya demi bukti bila bukti native yang sah sudah ada.", true},
		{"Jangan deploy. Jangan mengulang deploy hanya demi bukti. Deploy native setelah verifikasi.", true},
		{"Jangan mengulang broad suite atau deploy hanya demi bukti atau mengubah produksi. Deploy native setelah verifikasi.", true},
		{"Do not repeat deployment solely to obtain evidence.", true},
		{"Jangan lakukan deploy buta.", true},
		{"Do not deploy. Do not repeat deployment solely to obtain evidence. Deploy production.", true},
		{"Jangan deploy. Jangan lakukan deploy buta. Deploy production.", true},
		{"Jangan lakukan deploy buta atau deploy production. Deploy production.", true},
		{"Do not repeat deployment solely to obtain evidence or change production. Deploy production.", true},
		{"Do not deploy unless authorized. Deploy production.", true},
	} {
		if got := FromInstructions(c.text); got.DenyDeploy != c.deny {
			t.Errorf("%q: %+v", c.text, got)
		}
	}
}

func TestCompletedNativeInspectionHeaderDoesNotRestrictNextDeveloper(t *testing.T) {
	prefix := "Native publication reconciliation: the retained source aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa has completed a source-bound read-only inspection; the current registered release does not contain that commit. "
	for _, tc := range []struct {
		text                   string
		readonly, push, deploy bool
	}{
		{prefix + "Reconcile the code and publish the approved result.", false, false, false},
		{prefix + "Reconcile the code. Do not deploy.", false, false, true},
		{prefix + "\nScope: read-only repository. Inspect code only.", true, true, true},
		{"Native publication reconciliation: a read-only inspection of code is required.", true, true, true},
	} {
		got := FromInstructions(tc.text)
		if got.ReadOnlyRepository != tc.readonly || got.DenyPush != tc.push || got.DenyDeploy != tc.deploy {
			t.Fatalf("historical scope crossed attempts: %+v", got)
		}
	}
}

func TestManualDeployCautionDoesNotBlockAutomatedPipeline(t *testing.T) {
	for _, tc := range []struct {
		text       string
		push, deny bool
	}{
		{"Jangan deploy manual.", false, false},
		{"Do not deploy manually.", false, false},
		{"Jangan lakukan deploy secara manual ke production.", false, false},
		{"Do not manually deploy to production.", false, false},
		{"Tolong perbaiki bug ini. Commit dan push ke dev. Jangan deploy manual.", false, false},
		{"Jangan deploy manual. Jangan deploy.", false, true},
		{"Jangan deploy manual atau otomatis.", false, true},
		{"Jangan deploy manual atau push.", true, true},
		{"Do not deploy to production.", false, true},
	} {
		got := FromInstructions(tc.text)
		if got.DenyPush != tc.push || got.DenyDeploy != tc.deny {
			t.Errorf("%q: got %+v, want push=%v deny=%v", tc.text, got, tc.push, tc.deny)
		}
	}
}

func TestFalsePositiveAssertionDoesNotProhibitDeployment(t *testing.T) {
	for _, tc := range []struct {
		text       string
		push, deny bool
	}{
		{"- [ ] Tidak ada false positive: deployment `building` untuk commit yang berbeda dari active release tidak disentuh\n- [ ] Commit dan push ke branch `dev`", false, false},
		{"No false positive: deployment for other commits must not be touched.", false, false},
		{"Tanpa false positive: deployment lain tetap aman.", false, false},
		{"Tidak ada false positive. Jangan deploy.", false, true},
		{"Tidak ada deployment.", false, true},
	} {
		got := FromInstructions(tc.text)
		if got.DenyPush != tc.push || got.DenyDeploy != tc.deny {
			t.Errorf("%q: got %+v, want push=%v deny=%v", tc.text, got, tc.push, tc.deny)
		}
	}
}

func TestRunnerPushCautionDoesNotBlockManagedAutoDeploy(t *testing.T) {
	for _, tc := range []struct {
		text       string
		push, deny bool
	}{
		{"Jangan melakukan push langsung ke main atau menjalankan deploy manual ke Cloudflare Pages dari dalam sesi runner. Setelah verifikasi lulus, biarkan pipeline auto-deploy Cuan yang melakukan merge ke main dan deploy ke Cloudflare Pages.", false, false},
		{"Do not push directly to main from inside the runner session. Let Cuan auto-deploy merge and deploy.", false, false},
		{"Jangan melakukan push langsung ke main dari dalam sesi runner.", true, false},
		{"Do not push. Do not deploy.", true, true},
		{"Jangan push ke repo. Biarkan pipeline auto-deploy Cuan yang merge.", true, false},
	} {
		got := FromInstructions(tc.text)
		if got.DenyPush != tc.push || got.DenyDeploy != tc.deny {
			t.Errorf("%q: got %+v, want denyPush=%v denyDeploy=%v", tc.text, got, tc.push, tc.deny)
		}
	}
}

func TestMismatchConditionDoesNotProhibitDeployment(t *testing.T) {
	for _, tc := range []struct {
		text       string
		push, deny bool
	}{
		{"1. Identifikasi akar masalah mengapa direktori target <digest> bisa ada dalam kondisi tidak cocok dengan payload atau bagaimana skrip deploy memanggil install-runtime-cache-maintenance.py.\n5. Commit dan push perubahan ke branch dev agar pipeline deployment otomatis dapat memproses rilis berikutnya.", false, false},
		{"Gabungkan dan push perubahan yang sudah terverifikasi ke branch dev agar pipeline deployment otomatis dapat memproses rilis berikutnya, tanpa menjalankan deployment manual.", false, false},
		{"The pinned tools do not match; fix the deploy script and release.", false, false},
		{"Jika tools tidak cocok, jangan deploy ke production.", false, true},
	} {
		got := FromInstructions(tc.text)
		if got.DenyPush != tc.push || got.DenyDeploy != tc.deny {
			t.Errorf("%q: got %+v, want denyPush=%v denyDeploy=%v", tc.text, got, tc.push, tc.deny)
		}
	}
}

func TestStructuredPublicationContractOverridesTextHeuristics(t *testing.T) {
	allowAll := FormatContract(true, true, false) + "\nデプロイしないでください / jangan deploy / tidak cocok dengan skrip deploy"
	got := FromInstructions(allowAll)
	if got.ReadOnlyRepository || got.DenyPush || got.DenyDeploy {
		t.Fatalf("structured contract should override text heuristics: %+v", got)
	}

	readOnly := FormatContract(true, true, true) + "\nImplement and deploy this feature"
	gotRO := FromInstructions(readOnly)
	if !gotRO.ReadOnlyRepository || !gotRO.DenyPush || !gotRO.DenyDeploy {
		t.Fatalf("read_only_repository=true must deny push and deploy: %+v", gotRO)
	}

	pushOnly := FormatContract(true, false, false) + "\nDeploy everything"
	gotPO := FromInstructions(pushOnly)
	if gotPO.ReadOnlyRepository || gotPO.DenyPush || !gotPO.DenyDeploy {
		t.Fatalf("allow_push=true allow_deploy=false failed: %+v", gotPO)
	}
}

func TestUpsertContractUpdatesOrInsertsManagedContract(t *testing.T) {
	initial := "Cuan managed delegation v1.\nApproved scope digest: abc123\n" +
		FormatContract(false, false, false) +
		"\nFix Inbox search toggle\n\nProject guidance snapshot:\n```cuan-project-context\nauto_deploy=true\n```"
	updated := UpsertContract(initial, true, true, false)
	if !strings.Contains(updated, "Approved scope digest: abc123\n") {
		t.Fatalf("lost scope digest: %s", updated)
	}
	if strings.Contains(updated, "allow_push=false") || strings.Contains(updated, "allow_deploy=false") {
		t.Fatalf("old contract remained: %s", updated)
	}
	if got := FromInstructions(updated); got.DenyPush || got.DenyDeploy || got.ReadOnlyRepository {
		t.Fatalf("expected updated policy to allow push and deploy, got %+v", got)
	}

	withoutContract := "Cuan managed delegation v1.\nApproved scope digest: abc123\nFix Inbox search toggle"
	inserted := UpsertContract(withoutContract, true, true, false)
	if got := FromInstructions(inserted); got.DenyPush || got.DenyDeploy || got.ReadOnlyRepository {
		t.Fatalf("expected inserted policy to allow push and deploy, got %+v", got)
	}
}

// A descriptive "tanpa <noun>" earlier in the sentence must not reach across a
// later imperative and swallow an explicitly approved push. This exact
// continuation shipped a completed implementation that could never be
// published: the push stage was silently forbidden, so the task cycled through
// repeated attempts and ended blocked with an unpushed local commit.
func TestDescriptiveTanpaDoesNotForbidLaterApprovedPush(t *testing.T) {
	raw, err := os.ReadFile("testdata/approved_push_after_description_clause.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got := FromInstructions(string(raw)); got.DenyPush || got.DenyDeploy || got.ReadOnlyRepository {
		t.Fatalf("approved 'commit dan push ke branch task' was read as a prohibition: %+v", got)
	}
	for _, text := range []string{
		"Tampilkan nama project tanpa badge di judul, lalu commit dan push ke branch task.",
		"Header tetap rapi tanpa jarak tambahan; kemudian push ke branch task.",
		"Keep the layout clean without extra spacing. Then push the task branch.",
	} {
		if got := FromInstructions(text); got.DenyPush {
			t.Errorf("%q: descriptive limit forbade the following push: %+v", text, got)
		}
	}
	// An explicit prohibition still wins, even next to a later instruction.
	for _, text := range []string{
		"Jangan push ke main. Lalu deploy.",
		"Tanpa push atau deploy.",
		"Do not push or deploy.",
	} {
		if got := FromInstructions(text); !got.DenyPush {
			t.Errorf("%q: explicit prohibition lost: %+v", text, got)
		}
	}
}

func TestRequiresPublicationClassifiesOnlyPublicationCriteria(t *testing.T) {
	for _, text := range []string{
		"Perubahan di-commit dan di-push ke branch task.",
		"Merge the verified change into main and deploy it to production.",
		"Hasil dirilis ke branch remote origin.",
		"Open a pull request and merge it once verified.",
		"Terbitkan hasil ke produksi.",
	} {
		if !RequiresPublication(text) {
			t.Errorf("%q: expected a publication requirement", text)
		}
	}
	// Product/artifact nouns that merely contain the same word are not
	// publication destinations.
	for _, text := range []string{
		"Kirim push notification saat pesanan baru masuk.",
		"Tulis release notes untuk versi berikutnya.",
		"Perbarui deploy script agar memakai env baru.",
		"Add a pull request template for contributors.",
		"Reader should see a clean layout without extra spacing.",
		"Login berhasil dan data tersimpan.",
	} {
		if RequiresPublication(text) {
			t.Errorf("%q: misclassified a non-publication criterion", text)
		}
	}
}

func TestContractLineOnlyParsedFromLeadingHeader(t *testing.T) {
	quotedReadOnly := "Publication policy contract: allow_push=false allow_deploy=false read_only_repository=true"
	writableHeader := "Cuan managed delegation v1.\nApproved scope digest: abc123\nPublication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nFix the checkout.\nPrior context quoted:\n" + quotedReadOnly + "\nDone."
	if got := FromInstructions(writableHeader); got.ReadOnlyRepository || got.DenyPush || got.DenyDeploy {
		t.Fatalf("quoted body contract line overrode writable header: %+v", got)
	}
	if !HasExplicitPushGrant(writableHeader) {
		t.Fatal("expected HasExplicitPushGrant to read leading header contract")
	}

	noHeaderContract := "Cuan managed delegation v1.\nApproved scope digest: abc123\nImplement feature.\nQuoted old line:\n" + quotedReadOnly + "\n"
	if got := FromInstructions(noHeaderContract); got.ReadOnlyRepository || got.DenyPush || got.DenyDeploy {
		t.Fatalf("quoted body contract line without header locked task: %+v", got)
	}
	if HasExplicitPushGrant(noHeaderContract) {
		t.Fatal("expected HasExplicitPushGrant to ignore body lines")
	}

	updated := UpsertContract(writableHeader, false, false, true)
	if !strings.Contains(updated, "Approved scope digest: abc123\n"+quotedReadOnly+"\nFix the checkout.") {
		t.Fatalf("expected UpsertContract to update leading header: %q", updated)
	}
	if !strings.Contains(updated, "Prior context quoted:\n"+quotedReadOnly+"\nDone.") {
		t.Fatalf("expected UpsertContract to preserve quoted body line: %q", updated)
	}

	updatedFromNone := UpsertContract(noHeaderContract, true, true, false)
	if !strings.HasPrefix(updatedFromNone, "Cuan managed delegation v1.\nApproved scope digest: abc123\nPublication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nImplement feature.") {
		t.Fatalf("expected UpsertContract to insert header contract without touching body: %q", updatedFromNone)
	}
	if !strings.Contains(updatedFromNone, "Quoted old line:\n"+quotedReadOnly) {
		t.Fatalf("expected UpsertContract to leave quoted body contract untouched: %q", updatedFromNone)
	}
}
