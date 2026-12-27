// Contact fixture data for Inbox UI verification (customers, agents, and
// mixed task-status rows covering Diskusi, Dikerjakan, and Selesai tabs).

export function createContactsFixture(room, now) {
  const contact = {
    id: room,
    conversation_id: room,
    name: 'Website pelanggan',
    type: 'customer',
    email: 'customer@example.test',
    unread_count: 0,
    status: 'online',
    last_message: 'The work is queued waiting for the active project task to complete. [View work](/tasks/work)',
    updated_at: now,
    task_count: 5,
    active_tasks: 1,
  }

  const extraContacts = [
    { id: 'c-fahmi', conversation_id: 'c-fahmi', name: 'fahmi putra', type: 'customer', email: 'fahmi@example.test', unread_count: 0, status: 'online', is_online: true, last_message: 'Biar kami aktifkan', updated_at: now, task_count: 0, active_tasks: 0 },
    { id: 'c-kisworo', conversation_id: 'c-kisworo', name: 'kisworo izar', type: 'customer', email: 'kisworo@example.test', unread_count: 0, status: 'offline', last_message: 'Customer reply draft: Halo sob! Akses...', updated_at: now, task_count: 1, active_tasks: 0, done_tasks: 1, resolved: false },
    { id: 'c-azizoke', conversation_id: 'c-azizoke', name: 'azizoke 2022-05-30 09:30:43', type: 'customer', email: 'azizoke@example.test', unread_count: 0, status: 'offline', last_message: 'Email lama kenapa sob', updated_at: now, task_count: 0, active_tasks: 0 },
    { id: 'c-anon', conversation_id: 'c-anon', name: 'Visitor #3f8a91', type: 'customer', email: '', unread_count: 0, status: 'offline', last_message: 'Tanya produk kak', updated_at: now, task_count: 0, active_tasks: 0 },
    { id: 'c-agent', conversation_id: 'c-agent', name: 'Penyederhanaan Timeline Task Chat', type: 'agent', agent_id: 'agent_cuan', avatar: '🤖', unread_count: 0, status: 'online', project_id: 'proj-cuan', project_name: 'cuan', last_message: 'Termasuk posisi judul task lain sejajar itu...', updated_at: now, task_count: 1, active_tasks: 1, active_substage: 'Checking result' },
    { id: 'c-qa-isolated', conversation_id: 'c-qa-isolated', name: 'Task Test Conversation', type: 'agent', agent_id: 'agent_cuan', avatar: '🤖', actor_type: 'task_session', actor_handle: '@cuan', created_by_task_id: 'work', unread_count: 0, status: 'online', last_message: 'Halo @cuan, uji percakapan terisolasi.', updated_at: now, has_messages: true, message_count: 2, task_count: 0, active_tasks: 0 },
    { id: 'c-pub-held', conversation_id: 'c-pub-held', name: '@cuan', type: 'agent', agent_id: 'agent_cuan', avatar: '🤖', unread_count: 0, status: 'online', last_message: 'Perubahan sudah lolos pemeriksaan, tetapi proses penayangannya masih tertahan.', updated_at: now, task_count: 1, active_tasks: 0, review_tasks: 1 },
    { id: 'c-review', conversation_id: 'c-review', name: 'Peringatan Kapasitas Server', type: 'agent', agent_id: 'agent_cuan', avatar: '🤖', unread_count: 0, status: 'online', last_message: 'Hasil optimasi selesai diperiksa.', updated_at: now, task_count: 1, active_tasks: 0, review_tasks: 1 },
    { id: 'c-queued', conversation_id: 'c-queued', name: 'Pindahkan Tombol New Work', type: 'agent', agent_id: 'agent_cuan', avatar: '🤖', unread_count: 0, status: 'online', project_id: 'proj-cuan', project_name: 'cuan', last_message: 'The work is queued waiting for the active project task to complete.', updated_at: now, task_count: 1, queued_tasks: 1, active_tasks: 0 },
    { id: 'c-queued-review', conversation_id: 'c-queued-review', name: 'Perbaiki Validasi Respons Review', type: 'agent', agent_id: 'agent_cuan', avatar: '🤖', unread_count: 0, status: 'online', last_message: 'Pekerjaan masuk dalam antrean', updated_at: now, task_count: 2, queued_tasks: 1, review_tasks: 1, active_tasks: 0, active_substage: 'Queued' },
    { id: 'c-blocked', conversation_id: 'c-blocked', name: 'Perbaiki Login Tertahan', type: 'agent', agent_id: 'agent_cuan', avatar: '🤖', unread_count: 0, status: 'online', last_message: 'Belum bisa dilanjutkan karena akses repositori belum tersedia.', updated_at: now, task_count: 1, active_tasks: 0, failed_tasks: 1 },
    { id: 'c-blocked-empty', conversation_id: 'c-blocked-empty', name: 'Pekerjaan Tertahan Tanpa Pesan', type: 'agent', agent_id: 'agent_cuan', avatar: '🤖', unread_count: 0, status: 'online', project_id: 'proj-cuan', project_name: 'cuan', last_message: 'No messages yet.', updated_at: now, task_count: 1, active_tasks: 0, failed_tasks: 1, has_messages: false, message_count: 0 },
    { id: 'c-autodone', conversation_id: 'c-autodone', name: 'Hasil Pemeriksaan Terbaru', type: 'agent', agent_id: 'agent_cuan', avatar: '🤖', unread_count: 2, status: 'online', last_message: 'Hasil pekerjaan sudah selesai dan diverifikasi.', updated_at: now, task_count: 1, active_tasks: 0, done_tasks: 1 },
    { id: 'c-done-reopened', conversation_id: 'c-done-reopened', name: 'Kontras Ikon Hover Navbar', type: 'agent', agent_id: 'agent_cuan', avatar: '🤖', unread_count: 0, status: 'online', last_message: 'Ikonnya masih kurang kontras saat hover', updated_at: now, task_count: 1, active_tasks: 0, done_tasks: 1, has_followup_activity: true },
    // Mirrors the completion envelope the server actually sends
    // (inbox_review_evaluation.go): a generic intro, an optional result heading,
    // then the real summary and the task link. The Inbox list must surface the
    // summary, not truncate to "Pekerjaan telah selesai dan…".
    { id: 'c-done-unread', conversation_id: 'c-done-unread', name: 'Rapikan Penanda Unread dan Navigasi Bawah', type: 'agent', agent_id: 'agent_cuan', avatar: '🤖', unread_count: 3, status: 'online', last_message: 'Pekerjaan telah selesai dan diverifikasi.\n\n### Ringkasan Hasil\nPenanda belum dibaca kini titik bulat halus dan label navigasi bawah memakai Bahasa Indonesia.\n\n[View work](/tasks/c-done-unread-task)', updated_at: new Date(Date.parse(now) - 4000).toISOString(), task_count: 1, active_tasks: 0, done_tasks: 1 },
    { id: 'c-sys1', conversation_id: 'c-sys1', name: 'Rotasi Dinamis Kata Status Kerja Asisten', type: 'agent', agent_id: 'agent_cuan', avatar: '🤖', unread_count: 0, status: 'online', resolved: true, only_system_notices: true, last_message: 'Sistem baru saja diperbarui. Pekerjaan Anda tersimpan aman dan dilanjutkan secara otomatis...', updated_at: now, task_count: 1, active_tasks: 0, done_tasks: 1 },
    { id: 'c-sys2', conversation_id: 'c-sys2', name: 'Penyelarasan Desain UI Chat Reference', type: 'agent', agent_id: 'agent_cuan', avatar: '🤖', unread_count: 0, status: 'online', resolved: true, only_system_notices: true, last_message: 'Sistem baru saja diperbarui. Pekerjaan Anda tersimpan aman dan dilanjutkan secara otomatis...', updated_at: now, task_count: 1, active_tasks: 0, done_tasks: 1 },
    { id: 'c-sys3', conversation_id: 'c-sys3', name: 'Standarisasi Warna & Ikon Status Task', type: 'agent', agent_id: 'agent_cuan', avatar: '🤖', unread_count: 0, status: 'online', resolved: true, only_system_notices: true, last_message: 'Sistem baru saja diperbarui. Pekerjaan Anda tersimpan aman dan dilanjutkan secara otomatis...', updated_at: now, task_count: 1, active_tasks: 0, done_tasks: 1 },
  ]

  return { contact, extraContacts, contactsList: [contact, ...extraContacts] }
}
