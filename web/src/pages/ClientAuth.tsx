import type { App, ClientAuthMode } from '../api'
import { Icon, Tag } from '../ui'
import { cn } from '@/lib/utils'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'

/** Names and one-line explanations of the three client auth modes. */
export const authModes: readonly { mode: ClientAuthMode; name: string; hint: string }[] = [
  { mode: 'enforce', name: '强制', hint: '客户端必须携带本应用的 client 令牌，否则拿不到任何配置（401）。' },
  { mode: 'warn', name: '观察', hint: '不带令牌也能读到非敏感配置，但实例会被标为“未带令牌”，SDK 日志里会提示。开启强制前用它找出还没配令牌的实例。' },
  { mode: 'off', name: '关闭', hint: '内网任何人都能读到非敏感配置。敏感配置始终需要令牌。' },
]

export const authModeName: Record<ClientAuthMode, string> = { enforce: '强制', warn: '观察', off: '关闭' }

/** The tag an app card shows for its effective client auth mode. */
export function AuthTag({ app, className }: { app: Pick<App, 'clientAuthEffective' | 'anonymousClients'>; className?: string }) {
  const m = app.clientAuthEffective
  const anon = app.anonymousClients > 0 ? `，${app.anonymousClients} 个实例未带令牌` : ''
  if (m === 'enforce') return <Tag tone="indigo" className={className} title="客户端必须携带令牌"><Icon name="lock" size={11} />客户端鉴权</Tag>
  if (m === 'warn') return <Tag tone="amber" className={className} title={`观察模式：不带令牌仍可拉取${anon}`}><Icon name="shieldAlert" size={11} />鉴权观察中{app.anonymousClients > 0 && ` · ${app.anonymousClients}`}</Tag>
  return <Tag tone="red" className={className} title={`未开启客户端鉴权：内网任何人都能读到非敏感配置${anon}`}><Icon name="unlock" size={11} />未开启鉴权</Tag>
}

/** Radio cards for picking a client auth mode. */
export function AuthModePicker({ value, onChange, disabled, defaultMode }: { value: ClientAuthMode; onChange: (m: ClientAuthMode) => void; disabled?: boolean; defaultMode?: ClientAuthMode }) {
  return (
    <RadioGroup value={value} onValueChange={v => onChange(v as ClientAuthMode)} disabled={disabled} className="gap-2" aria-label="客户端鉴权">
      {authModes.map(m => (
        <label key={m.mode} className={cn('flex cursor-pointer items-start gap-3 rounded-lg border p-3 transition-colors has-[:disabled]:cursor-not-allowed has-[:disabled]:opacity-70',
          value === m.mode ? 'border-primary/60 bg-primary/5' : 'hover:bg-muted/50')}>
          <RadioGroupItem value={m.mode} className="mt-0.5" />
          <span className="min-w-0 space-y-0.5">
            <span className="flex items-center gap-2 text-sm font-medium">{m.name}{m.mode === defaultMode && <span className="text-xs font-normal text-muted-foreground">默认</span>}</span>
            <span className="block text-sm leading-relaxed text-muted-foreground">{m.hint}</span>
          </span>
        </label>
      ))}
    </RadioGroup>
  )
}
