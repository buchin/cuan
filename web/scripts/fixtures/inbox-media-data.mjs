// Media fixture data for UI verification (mirrors handleListMedia response shape).

export function createMediaFixture(now) {
  const baseMs = Date.parse(now)
  const items = [
    {
      id: 'media-img-1',
      name: 'tangkapan-produk.png',
      type: 'image/png',
      size: 204800,
      url: '/api/v1/chat/attachments/media-img-1',
      created_at: new Date(baseMs - 3600e3).toISOString(),
      source: 'chat',
      room: { id: 'work-fixture', title: 'Website pelanggan' },
      message_id: 'source',
      sender: 'Fahmi',
    },
    {
      id: 'media-pdf-1',
      name: 'CV Mohammad Masbuchin.pdf',
      type: 'application/pdf',
      size: 167272,
      url: '/api/v1/chat/attachments/media-pdf-1',
      public_url: 'https://app.cuan.work/api/chat/attachments/media-pdf-1',
      created_at: new Date(baseMs - 86400e3).toISOString(),
      source: 'visitor',
      room: { id: 'c-anon', title: 'Visitor #3f8a91' },
      message_id: 'cv-msg',
      sender: 'Visitor #3f8a91',
    },
    {
      id: 'media-pdf-2',
      name: 'arsip-tambahan.pdf',
      type: 'application/pdf',
      size: 4096,
      url: '/api/v1/chat/attachments/media-pdf-2',
      created_at: new Date(baseMs - 2 * 86400e3).toISOString(),
      source: 'chat',
      room: { id: 'work-fixture', title: 'Website pelanggan' },
      message_id: 'notes-msg',
      sender: 'Owner',
    },
    {
      id: 'media-orphan-1',
      name: 'arsip-lama.pdf',
      type: 'application/pdf',
      size: 65536,
      url: '/api/v1/chat/attachments/media-orphan-1',
      created_at: new Date(baseMs - 30 * 86400e3).toISOString(),
      source: 'chat',
      room: { id: '', title: '' },
    },
    {
      id: 'media-cust-1',
      name: 'bukti-transfer.jpg',
      type: 'image/jpeg',
      size: 51200,
      url: '/api/v1/chat/attachments/media-cust-1',
      created_at: new Date(baseMs - 5 * 86400e3).toISOString(),
      source: 'visitor',
      room: { id: 'c-fahmi', title: 'fahmi putra' },
      message_id: 'cust-msg',
      sender: 'fahmi putra',
    },
  ]

  // 60 older filler files push the deep-link target below the 50-item first
  // page (newest-first order), proving ?file= resolution beyond page one.
  for (let i = 0; i < 60; i++) {
    items.push({
      id: `media-filler-${i}`,
      name: `arsip-filler-${String(i).padStart(2, '0')}.pdf`,
      type: 'application/pdf',
      size: 1024 * (i + 1),
      url: `/api/v1/chat/attachments/media-filler-${i}`,
      created_at: new Date(baseMs - (10 + i) * 86400e3).toISOString(),
      source: 'chat',
      room: { id: '', title: '' },
    })
  }

  function mediaFixtureList(reqUrl) {
    const u = new URL(reqUrl)
    const q = (u.searchParams.get('q') || '').trim().toLowerCase()
    const type = u.searchParams.get('type') || ''
    const source = u.searchParams.get('source') || ''
    const sort = u.searchParams.get('sort') || 'newest'
    const limit = Math.min(100, Math.max(1, Number(u.searchParams.get('limit')) || 50))
    const offset = Math.max(0, Number(u.searchParams.get('offset')) || 0)

    let rows = items.filter(
      (it) =>
        (!q || it.name.toLowerCase().includes(q)) &&
        (!type ||
          (type === 'image' && it.type.startsWith('image/')) ||
          (type === 'text' && it.type.startsWith('text/')) ||
          (type === 'document' && it.type === 'application/pdf')) &&
        (!source || it.source === source),
    )

    if (sort === 'name') {
      rows = [...rows].sort((a, b) => a.name.localeCompare(b.name))
    } else if (sort === 'size') {
      rows = [...rows].sort((a, b) => b.size - a.size)
    } else {
      rows = [...rows].sort((a, b) => b.created_at.localeCompare(a.created_at))
    }

    return {
      items: rows.slice(offset, offset + limit),
      total: rows.length,
      has_more: offset + limit < rows.length,
    }
  }

  return { mediaFixtureItems: items, mediaFixtureList }
}
