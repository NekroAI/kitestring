import { Bot } from 'lucide-react'
import { cx } from '../../lib/util'
import { initial, modelFamily } from '../../lib/discuss'
import { ClaudeGlyph, CodexGlyph, DshGlyph } from '../../ui/brand'

// 参与者头像（R-556）：按模型名前缀匹配图标（Claude、OpenAI、Gemini、DeepSeek），认不出的用兜底图标；人用名字首字。
// 每位参与者按后端分配的颜色序号（0～7）上色：名字、头像描边、@ 高亮都用它。你本人是一方朱印。

export type Who = { kind: string; name: string; is_ai?: boolean | null; model?: string | null; tool?: string | null; color: number; state?: string; ai_state?: string | null }

export function aiDotClass(state?: string | null): string {
  switch (state) {
    case 'replying':
      return 'bg-accent animate-pulse'
    case 'processing':
      return 'bg-accent'
    case 'waiting':
      return 'bg-run'
    case 'stopped':
      return 'bg-wait'
    default:
      return 'bg-idle/70'
  }
}

const PALETTE = [
  { fg: 'var(--accent)', soft: 'var(--accent-soft)' },
  { fg: 'var(--run)', soft: 'var(--run-soft)' },
  { fg: 'var(--kind-model)', soft: 'var(--kind-model-soft)' },
  { fg: 'var(--kind-video)', soft: 'var(--kind-video-soft)' },
  { fg: 'var(--kind-image)', soft: 'var(--kind-image-soft)' },
  { fg: 'var(--kind-audio)', soft: 'var(--kind-audio-soft)' },
  { fg: 'var(--kind-font)', soft: 'var(--kind-font-soft)' },
  { fg: 'var(--wait)', soft: 'var(--wait-soft)' },
]
const OWNER = { fg: 'var(--seal)', soft: 'var(--reply-soft)' }
export const colorOf = (p: { kind: string; color: number }) => (p.kind === 'owner' ? OWNER : PALETTE[((p.color % PALETTE.length) + PALETTE.length) % PALETTE.length])

function GeminiGlyph() {
  return (
    <svg viewBox="0 0 24 24" aria-hidden>
      <defs>
        <linearGradient id="ks-gemini" x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#4f8df5" />
          <stop offset="1" stopColor="#a56ef0" />
        </linearGradient>
      </defs>
      <path fill="url(#ks-gemini)" d="M12 1.5c.5 5.6 4.9 10 10.5 10.5-5.6.5-10 4.9-10.5 10.5C11.5 16.9 7.1 12.5 1.5 12 7.1 11.5 11.5 7.1 12 1.5z" />
    </svg>
  )
}

export function Avatar({ p, size = 32, statusDot, className }: { p: Who; size?: number; statusDot?: boolean; className?: string }) {
  const c = colorOf(p)
  const isAI = p.kind === 'session' || !!p.is_ai
  const fam = p.kind === 'owner' ? null : modelFamily(p.model, p.tool, isAI)
  const g = Math.round(size * 0.56)
  const gone = p.state === 'removed'
  const showDot = !!statusDot && isAI && !gone && !!p.ai_state
  const dotSize = size <= 22 ? 'size-[7px]' : 'size-[9px]'
  if (p.kind === 'owner')
    return (
      <span
        aria-hidden
        className={cx('inline-flex shrink-0 items-center justify-center rounded-[7px] bg-seal font-display font-semibold text-seal-fg shadow-[inset_0_0_0_1.5px_rgb(255_255_255/0.28)]', className)}
        style={{ width: size, height: size, fontSize: size * 0.5 }}
      >
        {initial(p.name)}
      </span>
    )
  return (
    <span
      aria-hidden
      data-family={fam ?? 'person'}
      className={cx('relative inline-flex shrink-0 items-center justify-center rounded-full', gone && 'opacity-50 grayscale', className)}
      style={{ width: size, height: size, background: fam ? 'var(--surface-2)' : c.soft, boxShadow: `inset 0 0 0 1.5px ${c.fg}` }}
    >
      {fam ? (
        <span className="flex [&>svg]:size-full" style={{ width: g, height: g }}>
          {fam === 'claude' ? <ClaudeGlyph /> : fam === 'openai' ? <CodexGlyph className="text-fg" /> : fam === 'gemini' ? <GeminiGlyph /> : fam === 'deepseek' ? <DshGlyph className="text-fg" /> : <Bot style={{ color: c.fg }} />}
        </span>
      ) : (
        <span className="font-display font-semibold" style={{ color: c.fg, fontSize: size * 0.46 }}>
          {initial(p.name)}
        </span>
      )}
      {showDot && <span data-ai-dot={p.ai_state} className={cx('absolute -right-0.5 -bottom-0.5 rounded-full ring-[1.5px] ring-surface', dotSize, aiDotClass(p.ai_state))} />}
    </span>
  )
}
