import { locale } from './index'

const WAITING_PHRASE_PAIRS: ReadonlyArray<readonly [zh: string, en: string]> = [
  ['吃白饭', 'daydreaming'],
  ['偷吃token', 'munching tokens'],
  ['用1kb大脑思考', 'thinking with a 1 KB brain'],
  ['手撕代码', 'hand-crafting code'],
  ['攻击你的余额', 'raiding your balance'],
  ['雷霆大思考', 'thunder-thinking'],
  ['陷入长考', 'deep in thought'],
  ['梳理思路', 'connecting the dots'],
  ['整理上下文', 'organizing context'],
  ['推敲细节', 'weighing the details'],
  ['组织回答', 'structuring the answer'],
  ['检查逻辑', 'checking the logic'],
  ['综合分析', 'synthesizing findings'],
  ['整理要点', 'distilling key points'],
  ['逐步推演', 'reasoning step by step'],
  ['理解问题', 'understanding the question'],
  ['分析关键条件', 'analyzing constraints'],
  ['考虑不同方案', 'comparing approaches'],
  ['补充细节', 'filling in details'],
  ['细化处理步骤', 'refining steps'],
  ['梳理关联信息', 'linking context'],
  ['斟酌表达', 'polishing wording'],
  ['归纳重点', 'summarizing takeaways'],
  ['完善回答', 'refining the response'],
  ['整理结论', 'wrapping up conclusions'],
  ['思考下一步', 'planning the next step'],
]

export const WAITING_PHRASES: string[] = WAITING_PHRASE_PAIRS.map(([zh]) => zh)

const EN_BY_ZH = new Map<string, string>(WAITING_PHRASE_PAIRS)

export function localizeWaitingPhrase(zhPhrase: string): string {
  if (locale.value === 'zh-CN') return zhPhrase
  return EN_BY_ZH.get(zhPhrase) ?? zhPhrase
}
