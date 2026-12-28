// @vitest-environment node
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import {
  admitChatImages,
  CHAT_IMAGE_TYPES,
  chatImageFile,
  chatImageMime,
  chatImageType,
  inferAttachmentMime,
  pastedAsImage,
} from './chatImages'

describe('chat image types', () => {
  // The server's tests read the same file against its own rule.
  it('are the server rule', () => {
    const shared = JSON.parse(
      readFileSync(
        fileURLToPath(
          new URL(
            '../../../../../internal/files/domain/testdata/chat-image-types.json',
            import.meta.url
          )
        ),
        'utf8'
      )
    ) as string[]
    expect([...CHAT_IMAGE_TYPES].sort()).toEqual([...shared].sort())
  })

  it('read a media type as the server does', () => {
    expect(chatImageMime('IMAGE/PNG; charset=binary')).toBe('image/png')
    expect(chatImageMime(' image/jpeg ')).toBe('image/jpeg')
    expect(chatImageMime('image/heic')).toBeUndefined()
    expect(chatImageMime(undefined)).toBeUndefined()
  })

  it('judge a typed file by its type, an untyped one by its extension', () => {
    expect(chatImageType({ type: 'image/heic', name: 'a.png' })).toBeUndefined()
    expect(chatImageType({ type: '', name: 'IMG_1.JPG' })).toBe('image/jpeg')
    expect(chatImageType({ type: '', name: 'IMG_1.HEIC' })).toBeUndefined()
    expect(chatImageType({ type: '', name: 'png' })).toBeUndefined()
    expect(chatImageType({ type: '', name: '.png' })).toBeUndefined()
    // Only the listed extensions, never what every object inherits.
    expect(chatImageType({ type: '', name: 'photo.constructor' })).toBeUndefined()
    expect(chatImageType({ type: '', name: 'photo.__proto__' })).toBeUndefined()
  })

  it('take a pasted file as an image when typed image/* or untyped with an image extension', () => {
    expect(pastedAsImage(new File(['x'], 'a.heic', { type: 'image/heic' }))).toBe(true)
    expect(pastedAsImage(new File(['x'], 'a.heic'))).toBe(true)
    expect(pastedAsImage(new File(['x'], 'IMG_1.JPG'))).toBe(true)
    expect(pastedAsImage(new File(['x'], 'scan.BMP'))).toBe(true)
    expect(pastedAsImage(new File(['x'], 'a.txt', { type: 'text/plain' }))).toBe(false)
    expect(pastedAsImage(new File(['x'], 'notes.txt'))).toBe(false)
    expect(pastedAsImage(new File(['x'], 'README'))).toBe(false)
    expect(pastedAsImage(new File(['x'], 'photo.constructor'))).toBe(false)
  })

  it('keep the images a message may carry and name the last it may not', () => {
    const png = { mimeType: 'image/png', name: 'a.png' }
    const heic = { mimeType: 'image/heic', name: 'b.heic' }
    expect(admitChatImages([png, heic])).toEqual([
      [png],
      'b.heic：只支持 PNG、JPEG、WebP、GIF 图片',
    ])
    expect(admitChatImages([png])).toEqual([[png], ''])
    expect(admitChatImages([{ mimeType: 'image/bmp' }])[1]).toBe(
      '图片：只支持 PNG、JPEG、WebP、GIF 图片'
    )
  })

  it('retype a file only when its type is not already the chat one', () => {
    const typed = new File(['x'], 'a.png', { type: 'image/png' })
    expect(chatImageFile(typed)).toBe(typed)
    expect(chatImageFile(new File(['x'], 'b.JPEG', { type: '' }))?.type).toBe('image/jpeg')
    expect(chatImageFile(new File(['x'], 'c.bmp', { type: 'image/bmp' }))).toBeUndefined()
  })

  it('infers MIME types for C/C++ and common code/config extensions when browser type is empty', () => {
    expect(inferAttachmentMime({ type: '', name: 'main.cpp' })).toBe('text/x-c++')
    expect(inferAttachmentMime({ type: '', name: 'main.cc' })).toBe('text/x-c++')
    expect(inferAttachmentMime({ type: '', name: 'header.hpp' })).toBe('text/x-c++')
    expect(inferAttachmentMime({ type: '', name: 'kernel.c' })).toBe('text/x-c')
    expect(inferAttachmentMime({ type: '', name: 'App.kt' })).toBe('text/x-kotlin')
    expect(inferAttachmentMime({ type: '', name: 'View.swift' })).toBe('text/x-swift')
    expect(inferAttachmentMime({ type: '', name: 'app.rb' })).toBe('text/x-ruby')
    expect(inferAttachmentMime({ type: '', name: 'index.php' })).toBe('text/x-php')
    expect(inferAttachmentMime({ type: '', name: 'Cargo.toml' })).toBe('application/toml')
    expect(inferAttachmentMime({ type: '', name: 'settings.ini' })).toBe('text/plain')
  })
})
