-- Cross-device synced quick replies for the Terminal Composer
CREATE TABLE IF NOT EXISTS terminal_quick_replies (
    id TEXT PRIMARY KEY,
    title TEXT NOT NULL,
    content TEXT NOT NULL,
    shortcut TEXT NOT NULL DEFAULT '',
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS terminal_quick_replies_order_idx ON terminal_quick_replies(created_at DESC, sort_order ASC);

INSERT INTO terminal_quick_replies (id, shortcut, title, content, sort_order, created_at, updated_at) VALUES
('term-qr-continue', 'lanjut', 'Lanjutkan', 'Lanjutkan langkah berikutnya dan verifikasi hasilnya.', 0, NOW(), NOW()),
('term-qr-status', 'status', 'Cek status', 'Jelaskan status progres saat ini dan kendala yang ada.', 1, NOW(), NOW()),
('term-qr-test', 'test', 'Jalankan test', 'Jalankan test terkait dan tampilkan hasilnya.', 2, NOW(), NOW()),
('term-qr-fix', 'fix', 'Perbaiki error', 'Analisis akar masalah error terakhir dan perbaiki.', 3, NOW(), NOW())
ON CONFLICT (id) DO NOTHING;
