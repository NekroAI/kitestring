import { useState } from 'react'
import { ImageOff } from 'lucide-react'
import { t } from '../../i18n'
import { cx } from '../../lib/util'
import { FileSrcContext, Lightbox, ThumbImg, type FileSrc } from '../../ui/attach'
import { GRID_MAX, singleBox, gridCols, type Dim } from '../../lib/chatImages'
import type { FileRef } from './chat'

// 讨论里的图片（R-617）：和文件分开，按聊天软件的方式显示，不画文件名和大小。
// 一张：按原比例限宽高；两张及以上：宫格（2 张一行两张，4 张 2×2，其余三列），超过 9 张最后一格盖「+N」。
// 点任意一张进统一查看器（左右切换、下载都在查看器里）。加载前按宽高比占位，不跳动：发图时后端记下 w / h，旧消息没有就用量到的尺寸缓存，再没有就按 4:3。

const D = t.discuss
const sizes = new Map<string, { w: number; h: number }>() // 旧消息没有宽高时，加载完记一下，下次渲染直接占对位置

const dimOf = (f: FileRef): Dim | undefined => (f.w && f.h ? { w: f.w, h: f.h } : sizes.get(f.id))

function Tile({ f, group, src, className, style, more, lazy = true }: { f: FileRef; group: FileRef[]; src: FileSrc; className?: string; style?: React.CSSProperties; more?: number; lazy?: boolean }) {
  const [state, setState] = useState<'loading' | 'ok' | 'err'>('loading')
  return (
    <Lightbox f={f} group={group}>
      <button type="button" data-chat-image="" aria-label={t.attach.previewOf(f.name)} style={style} className={cx('relative block cursor-pointer overflow-hidden rounded-lg bg-surface-2 p-0 text-left', className)}>
        {state !== 'err' && (
          <FileSrcContext.Provider value={src}>
            <ThumbImg
              id={f.id}
              alt=""
              loading={lazy ? 'lazy' : undefined}
              draggable={false}
              onLoad={(e) => {
                const im = e.currentTarget
                if (!dimOf(f) && im.naturalWidth) sizes.set(f.id, { w: im.naturalWidth, h: im.naturalHeight })
                setState('ok')
              }}
              onError={() => setState('err')}
              className={cx('absolute inset-0 size-full object-cover transition-opacity duration-200', state === 'ok' ? 'opacity-100' : 'opacity-0')}
            />
          </FileSrcContext.Provider>
        )}
        {state === 'err' && (
          <span data-chat-image-fail="" className="absolute inset-0 flex items-center justify-center text-fg-3">
            <ImageOff className="size-6" />
          </span>
        )}
        {more ? <span data-chat-image-more="" className="tabular absolute inset-0 flex items-center justify-center bg-black/50 text-[20px] font-medium text-white">{D.imagesMore(more)}</span> : null}
      </button>
    </Lightbox>
  )
}

export function ChatImages({ images, group, src, compact }: { images: FileRef[]; group: FileRef[]; src: FileSrc; compact: boolean }) {
  if (!images.length) return null
  if (images.length === 1) {
    const f = images[0]
    const b = singleBox(dimOf(f), compact)
    return (
      <div data-chat-images="1" >
        <Tile f={f} group={group} src={src} className="max-w-full" style={{ width: b.w, aspectRatio: String(b.ratio) }} />
      </div>
    )
  }
  const shown = images.slice(0, GRID_MAX)
  const cols = gridCols(images.length)
  const maxW = compact ? 220 : 280
  return (
    <div data-chat-images={images.length} className="grid max-w-full gap-[3px]" style={{ width: maxW, gridTemplateColumns: `repeat(${cols}, minmax(0, 1fr))` }}>
      {shown.map((f, i) => (
        <Tile key={f.id} f={f} group={group} src={src} className="aspect-square w-full" more={i === GRID_MAX - 1 && images.length > GRID_MAX ? images.length - GRID_MAX : undefined} />
      ))}
    </div>
  )
}
