import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const attachmentsPath = path.resolve(__dirname, '../src/features/inbox/Attachments.tsx')
const inboxViewPath = path.resolve(__dirname, '../src/features/inbox/InboxView.tsx')
const chatCalmCssPath = path.resolve(__dirname, '../src/features/inbox/chat-calm.css')
const filePreviewModalPath = path.resolve(__dirname, '../src/components/dialogs/FilePreviewModal.tsx')

const attachmentsSrc = fs.readFileSync(attachmentsPath, 'utf8')
const inboxViewSrc = fs.readFileSync(inboxViewPath, 'utf8')
const chatCalmCssSrc = fs.readFileSync(chatCalmCssPath, 'utf8')
const filePreviewModalSrc = fs.readFileSync(filePreviewModalPath, 'utf8')

test('1. Multi-image detection in InboxView.tsx and Attachments.tsx', () => {
  // InboxView must check for multiple images before rendering
  assert.ok(
    inboxViewSrc.includes('allAttachments.filter(isImageAttachment).length > 1'),
    'InboxView.tsx must detect when a message has more than 1 image attachment'
  )
  assert.ok(
    inboxViewSrc.includes('<AttachmentGallery'),
    'InboxView.tsx must render AttachmentGallery for multi-image messages'
  )
  // Attachments.tsx must check for multiple images
  assert.ok(
    attachmentsSrc.includes('attachments.filter(isImageAttachment).length > 1'),
    'Attachments.tsx must detect when attachments contain more than 1 image'
  )
})

test('2. Calm responsive grid follows bubble width for any image count', () => {
  // Export verification
  assert.ok(
    attachmentsSrc.includes('export function AttachmentGallery'),
    'Attachments.tsx must export AttachmentGallery component'
  )
  assert.ok(
    attachmentsSrc.includes('export function AttachmentGalleryCell'),
    'Attachments.tsx must export AttachmentGalleryCell component'
  )

  // One calm layout for every count: two columns, consistent 4/3 cells.
  assert.ok(
    attachmentsSrc.includes('grid w-full grid-cols-2 gap-1.5'),
    'Gallery must use a single responsive two-column grid that follows bubble width'
  )
  assert.ok(
    attachmentsSrc.includes('aspect-[4/3] rounded-lg'),
    'Gallery cells must keep a consistent 4/3 ratio'
  )

  // The old per-count mosaic (fixed 320px cap, per-count heights and
  // col/row spans) is gone: it cropped landscape screenshots and felt rigid.
  for (const stale of ['max-w-[320px]', 'grid-rows-2', 'col-span-1 row-span-2', 'col-span-3 row-span-1', 'col-span-2 row-span-1', 'grid-cols-6', 'h-[160px] sm:h-[180px]', 'h-[220px] sm:h-[240px]', 'auto-rows-[100px]']) {
    assert.ok(
      !attachmentsSrc.includes(stale),
      `Gallery must not retain the rigid mosaic class ${stale}`
    )
  }
  assert.ok(
    !attachmentsSrc.includes('group-hover/cell:scale-105'),
    'Gallery thumbnails must not scale on hover'
  )
})

test('3. Tap/click opens the lightbox on the tapped image with gallery navigation', () => {
  assert.ok(
    attachmentsSrc.includes('onClick={() => setPreviewIndex(idx)}'),
    'AttachmentGallery must remember which image cell was tapped'
  )
  assert.ok(
    attachmentsSrc.includes('<FilePreviewModal'),
    'AttachmentGallery must render FilePreviewModal when an image is tapped'
  )
  assert.ok(
    attachmentsSrc.includes('galleryItems={images}') &&
    attachmentsSrc.includes('galleryIndex={previewIndex}') &&
    attachmentsSrc.includes('onGalleryNavigate={setPreviewIndex}'),
    'AttachmentGallery must hand the full sibling list and active index to the lightbox'
  )
  assert.ok(
    attachmentsSrc.includes('onDownload={() => download(previewAttachment)}'),
    'AttachmentGallery must bind download action to FilePreviewModal'
  )
  assert.ok(
    attachmentsSrc.includes("aria-label={`${t('Preview')} ${a.name}`}"),
    'AttachmentGalleryCell must provide accessible Preview aria-label'
  )
})

test('6. FilePreviewModal gallery navigation: buttons, counter, keys, swipe at Fit only', () => {
  assert.ok(
    filePreviewModalSrc.includes('data-testid="gallery-prev"') &&
    filePreviewModalSrc.includes('data-testid="gallery-next"') &&
    filePreviewModalSrc.includes('data-testid="gallery-counter"'),
    'Lightbox must render prev/next controls and an x / total counter'
  )
  assert.ok(
    filePreviewModalSrc.includes("t('Previous image')") &&
    filePreviewModalSrc.includes("t('Next image')"),
    'Gallery buttons must carry accessible Previous/Next image labels'
  )
  assert.ok(
    filePreviewModalSrc.includes("aria-live=\"polite\""),
    'Gallery counter must be announced to assistive tech'
  )
  assert.ok(
    filePreviewModalSrc.includes('h-11 w-11'),
    'Gallery buttons must meet the 44px touch target'
  )
  assert.ok(
    filePreviewModalSrc.includes("e.key === 'ArrowLeft'") &&
    filePreviewModalSrc.includes("e.key === 'ArrowRight'") &&
    filePreviewModalSrc.includes('trapDialogFocus(e)'),
    'Arrow keys must navigate without breaking the focus trap'
  )
  assert.ok(
    filePreviewModalSrc.includes('zoomLevel !== 1') && filePreviewModalSrc.includes('onTouchEnd'),
    'Swipe must only navigate at Fit zoom; zoomed-in gestures pan instead'
  )
  assert.ok(
    filePreviewModalSrc.includes('isImg && galleryTotal > 1'),
    'Gallery navigation must stay opt-in for image previews handed sibling images'
  )
  assert.ok(
    !filePreviewModalSrc.includes('!isSvg && galleryTotal'),
    'SVG gallery items must stay navigable instead of stranding the gallery'
  )
  assert.ok(
    filePreviewModalSrc.includes('const galleryControls = isGalleryNavEnabled') &&
    (filePreviewModalSrc.match(/\{galleryControls\}/g) || []).length >= 3,
    'Prev/next chrome must render in the raster, SVG-visual and raw-SVG stages'
  )
  assert.ok(
    filePreviewModalSrc.includes('(!error || isGalleryNavEnabled)') &&
    filePreviewModalSrc.includes('error && !isGalleryNavEnabled && errorPreview'),
    'Gallery stage (with controls) must stay mounted in the error state instead of unmounting with the error box'
  )
  assert.ok(
    filePreviewModalSrc.includes('onTouchStart={handleGalleryTouchStart}') &&
    filePreviewModalSrc.includes('onTouchEnd={handleGalleryTouchEnd}'),
    'Raster and SVG stages must share the same swipe handling'
  )
})

test('4. Non-image files (PDF/docs) remain accessible and unaffected by gallery layout', () => {
  // Non-image documents are filtered and rendered in standard file rows below the gallery
  assert.ok(
    attachmentsSrc.includes('const docs = attachments.filter((a) => !isImageAttachment(a))'),
    'AttachmentGallery must filter non-image documents'
  )
  assert.ok(
    attachmentsSrc.includes('<AttachmentFile key={doc.id} attachment={doc} internal={internal} />'),
    'AttachmentGallery must render documents using standard AttachmentFile component'
  )
})

test('5. Responsive styling on mobile (390px) and desktop without overflow', () => {
  assert.ok(
    !attachmentsSrc.includes('max-w-[320px]'),
    'AttachmentGallery must follow bubble width instead of a fixed 320px cap'
  )
  assert.ok(
    attachmentsSrc.includes('grid w-full grid-cols-2 gap-1.5') &&
    attachmentsSrc.includes('aspect-[4/3] rounded-lg'),
    'AttachmentGallery must keep a calm responsive grid with consistent cell ratios'
  )
  assert.ok(
    chatCalmCssSrc.includes('z-index: 10'),
    'chat-calm.css wa-markdown-footer must stay elevated above image thumbnails in imageOnly mode'
  )
})
