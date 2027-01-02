import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { setLocalePreference } from '@/shared/i18n'
import FilePreviewPane from './FilePreviewPane.vue'
import { useFilePreviewStore } from '@/features/file-preview'

const setFile = (kind: 'text' | 'markdown' | 'image' | 'pdf' | 'unsupported') => {
  const store = useFilePreviewStore()
  store.currentFile = {
    source: 'cloud-space',
    id: 'file-1',
    name:
      kind === 'unsupported'
        ? 'report.docx'
        : kind === 'pdf'
          ? 'report.pdf'
          : kind === 'image'
            ? 'photo.png'
            : `source.${kind === 'markdown' ? 'md' : 'html'}`,
    path: 'folder/source',
    size: 20,
    contentType:
      kind === 'text'
        ? 'text/html'
        : kind === 'pdf'
          ? 'application/pdf'
          : kind === 'image'
            ? 'image/png'
            : 'text/plain',
    previewKind: kind,
    previewable: kind !== 'unsupported',
  }
  return store
}

describe('FilePreviewPane', () => {
  it('shows executable-looking HTML as numbered source text', () => {
    const store = setFile('text')
    store.text = '<script>alert(1)</script>\n<img src=x>'
    const wrapper = mount(FilePreviewPane)

    expect(wrapper.find('script').exists()).toBe(false)
    expect(wrapper.find('img').exists()).toBe(false)
    expect(wrapper.text()).toContain('<script>alert(1)</script>')
    expect(wrapper.text()).toContain('1')
    expect(wrapper.text()).toContain('2')
    expect(wrapper.get('[aria-label="文件预览"]').classes()).toEqual(
      expect.arrayContaining(['workspace-material', 'border'])
    )
  })

  it('renders Markdown without creating external resource elements', () => {
    const store = setFile('markdown')
    store.text = '![remote](https://tracker.invalid/a.png)\n<a href="https://tracker.invalid">x</a>'
    const wrapper = mount(FilePreviewPane)

    expect(wrapper.find('img').exists()).toBe(false)
    expect(wrapper.find('a').exists()).toBe(false)
    expect(wrapper.text()).toContain('[image: remote]')
  })

  it('offers download-only fallback for Office files', async () => {
    const store = setFile('unsupported')
    const download = vi.spyOn(store, 'download').mockResolvedValue()
    const wrapper = mount(FilePreviewPane)

    expect(wrapper.text()).toContain('暂不支持在线预览此文件')
    const downloadButtons = wrapper
      .findAll('button')
      .filter((button) => button.text() === '下载文件')
    await downloadButtons[0]?.trigger('click')
    expect(download).toHaveBeenCalledOnce()
  })

  it('mounts direct image contentUrl for progressive decoding and wires @error to handleImageError', async () => {
    const store = setFile('image')
    store.contentUrl = 'https://storage.example.com/bucket/photo.png?sig=1'
    const onError = vi.spyOn(store, 'handleImageError').mockResolvedValue()
    const wrapper = mount(FilePreviewPane)

    const img = wrapper.get('img[alt="photo.png"]')
    expect(img.attributes('src')).toBe('https://storage.example.com/bucket/photo.png?sig=1')
    await img.trigger('error')
    expect(onError).toHaveBeenCalledOnce()
    wrapper.unmount()
  })

  it('embeds a verified PDF without sandboxing the browser PDF viewer', () => {
    const store = setFile('pdf')
    store.contentUrl = '/api/cloud-space/files/file-1/content'
    const wrapper = mount(FilePreviewPane)

    const iframe = wrapper.get('iframe[title="PDF 预览：report.pdf"]')
    expect(iframe.attributes('src')).toBe('/api/cloud-space/files/file-1/content')
    expect(iframe.attributes()).not.toHaveProperty('sandbox')
    expect(wrapper.find('button[aria-label="下载文件"]').exists()).toBe(true)
  })

  it('requests a layout-managed close without clearing the preview immediately', async () => {
    const store = setFile('text')
    const wrapper = mount(FilePreviewPane)

    await wrapper.get('button[aria-label="关闭预览"]').trigger('click')

    expect(wrapper.emitted('close')).toHaveLength(1)
    expect(store.currentFile?.name).toBe('source.html')
    expect(wrapper.get('[aria-label="文件预览"]').text()).toContain('source.html')
  })

  it('makes the preview inert while the close animation is running', () => {
    setFile('text')
    const wrapper = mount(FilePreviewPane, { props: { closing: true } })

    const pane = wrapper.get('[aria-label="文件预览"]')
    expect(pane.classes()).toContain('is-closing')
    expect(pane.attributes('aria-hidden')).toBe('true')
    expect(pane.attributes()).toHaveProperty('inert')
  })

  it('omits the size segment when file size is unknown or non-finite, and shows 0 B for empty files', async () => {
    const store = setFile('text')
    store.encoding = 'utf-8'
    if (store.currentFile) store.currentFile.size = -1
    const wrapper = mount(FilePreviewPane)

    const headerText = () => wrapper.get('header').text()
    expect(headerText()).toContain('文件空间')
    expect(headerText()).toContain('UTF-8')
    expect(headerText()).not.toContain('-1 B')
    expect(headerText()).not.toContain('·  ·')

    if (store.currentFile) store.currentFile.size = Number.NaN
    await wrapper.vm.$nextTick()
    expect(headerText()).not.toContain('NaN')

    if (store.currentFile) store.currentFile.size = 0
    await wrapper.vm.$nextTick()
    expect(headerText()).toContain('0 B')
    wrapper.unmount()
  })

  it('renders the unsaved-edit alertdialog and honors cancel and confirm actions', async () => {
    const store = setFile('text')
    store.text = 'original text'
    store.entryToken = 'tok-1'
    store.loadedBytes = 13
    store.totalBytes = 13
    if (store.currentFile) store.currentFile.size = 13
    store.startEdit()
    store.draftText = 'modified unsaved draft'

    const wrapper = mount(FilePreviewPane)
    const guardedClose = vi.fn()
    store.guardUnsaved(guardedClose)
    await wrapper.vm.$nextTick()

    expect(guardedClose).not.toHaveBeenCalled()
    const dialog = wrapper.get('[data-testid="preview-discard-dialog"]')
    expect(dialog.text()).toContain('放弃未保存的修改？')
    expect(dialog.text()).toContain('当前文件有未保存的编辑内容，切换或关闭后将丢失。')
    expect(wrapper.find('[role="alertdialog"]').exists()).toBe(true)

    await wrapper.get('[data-testid="preview-discard-cancel"]').trigger('click')
    expect(wrapper.find('[data-testid="preview-discard-dialog"]').exists()).toBe(false)
    expect(store.isEditing).toBe(true)
    expect(store.draftText).toBe('modified unsaved draft')
    expect(guardedClose).not.toHaveBeenCalled()

    store.guardUnsaved(guardedClose)
    await wrapper.vm.$nextTick()
    await wrapper.get('[data-testid="preview-discard-confirm"]').trigger('click')
    expect(wrapper.find('[data-testid="preview-discard-dialog"]').exists()).toBe(false)
    expect(store.isEditing).toBe(false)
    expect(guardedClose).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('renders localized English labels and PDF title in English locale', () => {
    setLocalePreference('en')
    const store = setFile('pdf')
    store.contentUrl = '/api/cloud-space/files/file-1/content'
    const wrapper = mount(FilePreviewPane)

    expect(wrapper.find('[aria-label="File preview"]').exists()).toBe(true)
    expect(wrapper.find('iframe[title="PDF preview: report.pdf"]').exists()).toBe(true)
    expect(wrapper.find('button[aria-label="Download file"]').exists()).toBe(true)
    expect(wrapper.find('button[aria-label="Close preview"]').exists()).toBe(true)
  })
})
