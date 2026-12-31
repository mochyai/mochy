import { expect, type Page } from '@playwright/test'

type Language = 'en' | 'zh-CN'

export interface AuditOptions {
  /** Additional i18n key namespaces (e.g. extension prefixes) to flag as leaked raw keys. */
  extraKeyPrefixes?: readonly string[]
  /** Domain-specific CJK tokens allowed to appear in English UI (e.g. uploaded filenames). */
  allowedCjk?: readonly string[]
}

const BASE_KEY_PREFIXES = [
  'theme',
  'accent',
  'forbidden',
  'notFound',
  'session',
  'devices',
  'spacePicker',
  'chat',
  'chatUi',
  'chatSession',
  'settings',
  'common',
  'apiError',
  'files',
  'env',
  'environments',
  'auth',
  'login',
  'space',
  'deliverables?',
  'monitor',
  'nav',
  'layout',
  'workspace',
  'tools?',
  'composer',
  'conversation',
  'preview',
  'terminal',
  'usage',
  'message',
  'errors?',
]

// Recheck while panels finish entering or outgoing controls leave the document.
export async function audit(page: Page, lang: Language, state: string, options?: AuditOptions) {
  await expect(page.locator('html')).toHaveAttribute('lang', lang)
  const keyPrefixes = [...BASE_KEY_PREFIXES, ...(options?.extraKeyPrefixes ?? [])]
  const allowedCjk = [...(options?.allowedCjk ?? [])]
  await expect
    .poll(
      () =>
        page.evaluate(
          ({ language, prefixes, allowed }) => {
            const issues = new Set<string>()
            if (document.documentElement.scrollWidth > innerWidth + 1)
              issues.add('document overflow')
            const brokenRe = new RegExp(
              `\\b(?:${prefixes.join('|')})\\.[a-zA-Z]\\w*|\\{\\{?\\s*\\w+\\s*\\}\\}?|\\{[a-zA-Z0-9_]+\\|[^{}]*\\}|\\b(?:undefined|NaN)\\b|\\[object Object\\]`
            )
            const singularPluralRe =
              /\b1 (?:items|files|chats|models|channels|turns|messages|tools|lines|matches|results|bytes|sessions|branches|retries|images|skills|chars|levels|previews|references|copies|bubbles|formats|requests|bindings|endpoints)\b/i
            const check = (source: string, value: string, el?: Element) => {
              const text = value.trim()
              if (!text) return
              if (language === 'en') {
                let scrubbed = text
                for (const token of allowed) {
                  if (token) scrubbed = scrubbed.split(token).join('')
                }
                if (
                  /[\u4e00-\u9fff\u3400-\u4dbf\u3000-\u303f\uff00-\uffef]/.test(scrubbed) &&
                  !(
                    /^(简体中文|中文)$/.test(scrubbed) &&
                    el?.closest(
                      '[data-testid="login-language-switch"],[role="radiogroup"][aria-label="Language"]'
                    )
                  )
                )
                  issues.add(source + ' CJK: ' + text)
                if (singularPluralRe.test(text)) issues.add(source + ' singular: ' + text)
              }
              if (brokenRe.test(text)) issues.add(source + ' broken: ' + text)
            }
            check('title', document.title)
            const controls =
              'button,[role=button],[role=tab],[role=radio],[role=switch],[role=menuitem]'
            const siblings = new Map<Element, DOMRect[]>()
            for (const el of document.body.querySelectorAll<HTMLElement>('*')) {
              // A display:contents wrapper has no box, but its text can still be painted.
              if (getComputedStyle(el).display === 'contents') {
                for (const node of el.childNodes) {
                  if (node.nodeType !== Node.TEXT_NODE) continue
                  const range = document.createRange()
                  range.selectNodeContents(node)
                  if (range.getClientRects().length) check(el.tagName, node.textContent ?? '', el)
                }
                continue
              }
              if (!el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })) continue
              const rect = el.getBoundingClientRect()
              if (!rect.width || !rect.height) continue
              for (const attr of ['aria-label', 'title', 'placeholder', 'alt'])
                check(attr, el.getAttribute(attr) ?? '', el)
              for (const node of el.childNodes)
                if (node.nodeType === Node.TEXT_NODE) check(el.tagName, node.textContent ?? '', el)
              if (!(el instanceof HTMLElement) || el.closest('[inert]')) continue
              const style = getComputedStyle(el)
              const control = el.matches(controls)
              const label = (
                el.getAttribute('aria-label') ||
                el.textContent?.trim() ||
                el.tagName
              ).slice(0, 60)
              if (
                el.clientWidth &&
                el.scrollWidth > el.clientWidth + 2 &&
                (control ||
                  el.matches('h1,h2,h3,header,[role=radiogroup],[role=tablist]') ||
                  (['hidden', 'clip'].includes(style.overflowX) &&
                    style.textOverflow !== 'ellipsis' &&
                    [...el.querySelectorAll(controls)].some((child) => {
                      if (child.closest('[inert]')) return false
                      // On mobile an empty button covers the entire sliding chat sheet.
                      // Only its exposed edge is meant to be tapped to resume the chat.
                      if (
                        child.matches('button:empty') &&
                        getComputedStyle(child).position === 'absolute' &&
                        child.clientWidth === child.parentElement?.clientWidth &&
                        child.clientHeight === child.parentElement.clientHeight
                      )
                        return false
                      const box = child.getBoundingClientRect()
                      return (
                        child.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true }) &&
                        box.width > 0 &&
                        (box.right > rect.right + 2 || box.left < rect.left - 2)
                      )
                    })))
              ) {
                // Some links extend the pointer target with an empty pseudo-element.
                const range = document.createRange()
                range.selectNodeContents(el)
                const content = range.getBoundingClientRect()
                if (
                  style.overflowX !== 'visible' ||
                  content.right > rect.right + 2 ||
                  content.left < rect.left - 2
                )
                  issues.add(
                    'clipped ' +
                      el.tagName +
                      ' ' +
                      label +
                      ' ' +
                      el.scrollWidth +
                      '/' +
                      el.clientWidth
                  )
              }
              if (control || el.matches('h1,h2,h3,[role=heading]')) {
                if (
                  el.scrollHeight > el.clientHeight + 2 &&
                  ['hidden', 'clip'].includes(style.overflowY)
                )
                  issues.add('vertical clip ' + label)
                // Inspect each label independently so an intentional subtitle or icon
                // does not count as a second line. This also works for line-height:normal.
                const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
                const range = document.createRange()
                for (let node = walker.nextNode(); node; node = walker.nextNode()) {
                  // Settings rows deliberately wrap their help text below the label.
                  if (
                    !node.textContent?.trim() ||
                    node.parentElement?.closest('.ms-row-sub, .ms-row span + p')
                  )
                    continue
                  range.selectNodeContents(node)
                  const lines = [...range.getClientRects()].filter(
                    (box) => box.width > 0 && box.height > 0
                  )
                  const first = lines[0]
                  if (first && lines.some((box) => box.top >= first.bottom - 1))
                    issues.add('wrapped ' + label)
                }
              }
              if (!control || !el.parentElement) continue
              const group = siblings.get(el.parentElement) ?? []
              if (
                group.some(
                  (r) =>
                    Math.min(rect.right, r.right) - Math.max(rect.left, r.left) > 2 &&
                    Math.min(rect.bottom, r.bottom) - Math.max(rect.top, r.top) > 2
                )
              )
                issues.add('overlap ' + label)
              group.push(rect)
              siblings.set(el.parentElement, group)
            }
            return [...issues]
          },
          { language: lang, prefixes: keyPrefixes, allowed: allowedCjk }
        ),
      { message: state, timeout: 2500 }
    )
    .toEqual([])
}
