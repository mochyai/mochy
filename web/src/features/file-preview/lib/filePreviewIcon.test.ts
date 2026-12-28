import { describe, expect, it } from 'vitest'
import {
  Code2,
  Database,
  File,
  FileAudio,
  FileBraces,
  FileSpreadsheet,
  FileTerminal,
  FileText,
  FileVideo,
  FileZip,
  Image,
  Presentation,
} from '@/shared/icons'
import { filePreviewIcon, filePreviewIconKind, fileTypeLabel } from './filePreviewIcon'

describe('filePreviewIcon', () => {
  it('classifies icon kinds directly from filename and MIME type', () => {
    expect(filePreviewIconKind('report.pdf')).toBe('doc')
    expect(filePreviewIconKind('sheet.csv')).toBe('sheet')
    expect(filePreviewIconKind('slides.pptx')).toBe('slide')
    expect(filePreviewIconKind('main.ts')).toBe('code')
    expect(filePreviewIconKind('settings.json')).toBe('config')
    expect(filePreviewIconKind('deploy.sh')).toBe('script')
    expect(filePreviewIconKind('data.sqlite')).toBe('db')
    expect(filePreviewIconKind('release.tar.gz')).toBe('archive')
    expect(filePreviewIconKind('banner.png')).toBe('image')
    expect(filePreviewIconKind('voice.mp3')).toBe('audio')
    expect(filePreviewIconKind('demo.mp4')).toBe('video')
  })

  it('falls back to previewKind when deliverable classifier returns generic file', () => {
    expect(filePreviewIconKind('README', undefined, 'markdown')).toBe('doc')
    expect(filePreviewIconKind('BLOB', undefined, 'pdf')).toBe('doc')
    expect(filePreviewIconKind('NOTES', undefined, 'text')).toBe('code')
    expect(filePreviewIconKind('THUMB', undefined, 'image')).toBe('image')
    expect(filePreviewIconKind('BINARY', undefined, 'unsupported')).toBe('file')
    expect(filePreviewIconKind('BINARY')).toBe('file')
  })

  it('maps every icon kind to its corresponding icon component', () => {
    expect(filePreviewIcon('report.pdf')).toBe(FileText)
    expect(filePreviewIcon('sheet.xlsx')).toBe(FileSpreadsheet)
    expect(filePreviewIcon('deck.pptx')).toBe(Presentation)
    expect(filePreviewIcon('app.ts')).toBe(Code2)
    expect(filePreviewIcon('config.yaml')).toBe(FileBraces)
    expect(filePreviewIcon('build.sh')).toBe(FileTerminal)
    expect(filePreviewIcon('schema.sql')).toBe(Database)
    expect(filePreviewIcon('pkg.zip')).toBe(FileZip)
    expect(filePreviewIcon('shot.webp')).toBe(Image)
    expect(filePreviewIcon('clip.wav')).toBe(FileAudio)
    expect(filePreviewIcon('movie.mov')).toBe(FileVideo)
    expect(filePreviewIcon('unknown.bin')).toBe(File)
    expect(filePreviewIcon('NOTES', undefined, 'text')).toBe(Code2)
  })

  it('formats uppercase file type labels from extensions or known MIME types', () => {
    expect(fileTypeLabel('report.pdf')).toBe('PDF')
    expect(fileTypeLabel(' notes.md/ ')).toBe('MD')
    expect(fileTypeLabel('archive.tar.gz')).toBe('GZ')

    // Dotfiles, trailing dots, overly long or non-alphanumeric extensions fall back to MIME
    expect(fileTypeLabel('.gitignore')).toBe('')
    expect(fileTypeLabel('trailing.')).toBe('')
    expect(fileTypeLabel('file.verylongext')).toBe('')
    expect(fileTypeLabel('file.my-ext')).toBe('')

    expect(fileTypeLabel('README', 'application/pdf; charset=utf-8')).toBe('PDF')
    expect(fileTypeLabel('doc', 'text/markdown')).toBe('MD')
    expect(fileTypeLabel('table', 'text/csv')).toBe('CSV')
    expect(fileTypeLabel('payload', 'application/json')).toBe('JSON')
    expect(fileTypeLabel('bundle', 'application/zip')).toBe('ZIP')
    expect(fileTypeLabel('raw', 'application/octet-stream')).toBe('')
    expect(fileTypeLabel('raw')).toBe('')
  })
})
