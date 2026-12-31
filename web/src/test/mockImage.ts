import { vi } from 'vitest'

export class MockImage {
  decoding = 'auto'
  height = 0
  naturalHeight = 0
  naturalWidth = 0
  onerror: (() => void) | null = null
  onload: (() => void) | null = null
  referrerPolicy = ''
  width = 0
  private srcValue = ''
  private readonly onLoadStart: (image: MockImage) => void

  constructor(onLoadStart: (image: MockImage) => void) {
    this.onLoadStart = onLoadStart
  }

  get src(): string {
    return this.srcValue
  }

  set src(value: string) {
    this.srcValue = value
    this.onLoadStart(this)
  }

  triggerLoad(width: number, height = width): void {
    this.width = width
    this.height = height
    this.naturalWidth = width
    this.naturalHeight = height
    this.onload?.()
  }

  triggerError(): void {
    this.onerror?.()
  }
}

export interface MockImageController {
  mockImages: MockImage[]
  imageBySrc: (srcPart: string) => MockImage
  imagesBySrc: (srcPart: string) => MockImage[]
  restore: () => void
}

export function installMockImage(): MockImageController {
  const mockImages: MockImage[] = []

  class InstalledMockImage extends MockImage {
    constructor() {
      super((image) => {
        mockImages.push(image)
      })
    }
  }

  vi.stubGlobal('Image', InstalledMockImage)

  const imagesBySrc = (srcPart: string): MockImage[] =>
    mockImages.filter((item) => item.src.includes(srcPart))

  const imageBySrc = (srcPart: string): MockImage => {
    const image = mockImages.find((item) => item.src.includes(srcPart))
    if (!image) throw new Error(`Missing preloaded image for ${srcPart}`)
    return image
  }

  const restore = () => {
    mockImages.length = 0
    vi.unstubAllGlobals()
  }

  return {
    mockImages,
    imageBySrc,
    imagesBySrc,
    restore,
  }
}
