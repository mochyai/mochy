export type AppLocale = 'zh-CN' | 'en'

export type LocalePreference = 'system' | AppLocale

export type TranslationParams = Record<string, string | number>

type ParamName<Raw extends string> = Raw extends `${infer Name}|${string}|${string}` ? Name : Raw

export type ExtractParams<S extends string> = S extends `${string}{${infer Raw}}${infer Rest}`
  ? ParamName<Raw> | ExtractParams<Rest>
  : never

type SameParams<Base extends string, Candidate extends string> = [ExtractParams<Base>] extends [
  ExtractParams<Candidate>,
]
  ? [ExtractParams<Candidate>] extends [ExtractParams<Base>]
    ? string
    : `Unexpected placeholder in translation: {${Exclude<ExtractParams<Candidate>, ExtractParams<Base>> & string}}`
  : `Missing placeholder in translation: {${Exclude<ExtractParams<Base>, ExtractParams<Candidate>> & string}}`

export type ExactLocaleShape<
  Base extends Record<string, string>,
  Candidate extends Record<keyof Base, string>,
> = {
  [K in keyof Base]: SameParams<Base[K], Candidate[K]>
} & Record<Exclude<keyof Candidate, keyof Base>, never>
