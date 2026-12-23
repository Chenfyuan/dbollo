// Export files (POST /api/export) and imports (POST /api/import); see docs/BACKUP.md.

export type SecretsMode = 'omitted' | 'encrypted'
export type ConflictMode = 'skip' | 'overwrite' | 'fail'

export interface BundleItem { key: string; value?: string; comment?: string; secret?: boolean; enc?: string }
export interface BundleConfig { namespace: string; release?: { version: number; title: string; createdAt: string; items: BundleItem[] }; draft?: BundleItem[] }
export interface BundleApp {
  id: string; name: string; description: string; clientAuthMode: string
  members: { username: string; role: string; envRoles?: Record<string, string> }[]
  namespaces: { name: string; format: string; public: boolean; linkApp?: string }[]
  envs: { name: string; releasePolicy?: unknown; clusters: { name: string; namespaces: BundleConfig[] }[] }[]
}
export interface Bundle {
  format: string; version: number; exportedAt: string; exportedBy: string; server?: string; drafts: boolean
  secrets: { mode: SecretsMode; count: number }
  envs: { name: string; description: string; protected: boolean }[]
  apps: BundleApp[]
}
export interface ImportOptions {
  dryRun: boolean; conflict: ConflictMode; publish: boolean; passphrase?: string
  apps?: string[]; envs?: string[]; envMap?: Record<string, string>; skipMembers?: boolean; skipPolicies?: boolean
}
export type ImportActionKind = 'env' | 'app' | 'namespace' | 'cluster' | 'member' | 'policy' | 'config'
export type ImportActionType = 'create' | 'update' | 'unchanged' | 'skip' | 'conflict' | 'error'
export interface ImportAction {
  kind: ImportActionKind; target: string; action: ImportActionType; detail?: string
  added?: string[]; changed?: string[]; removed?: string[]; missingSecrets?: string[]; publish?: boolean; result?: string
}
export interface ImportReport {
  dryRun: boolean; ok: boolean; conflict: ConflictMode; publish: boolean; aborted?: string
  warnings: string[]; summary: Partial<Record<ImportActionType, number>>; actions: ImportAction[]
}

export const BUNDLE_FORMAT = 'dbollo-export'
export const BUNDLE_VERSION = 1
export const MIN_PASSPHRASE = 12

/** Parses a file's text; throws an Error with a message for people. */
export function parseBundle(text: string): Bundle {
  let b: any
  try { b = JSON.parse(text) } catch { throw new Error('文件不是 JSON，选的可能不是导出文件') }
  if (!b || b.format !== BUNDLE_FORMAT) throw new Error('这不是 Dbollo 的导出文件')
  if (typeof b.version !== 'number' || b.version < 1) throw new Error('导出文件缺少格式版本')
  if (b.version > BUNDLE_VERSION) throw new Error(`导出文件的格式版本是 ${b.version}，比这个控制台支持的 ${BUNDLE_VERSION} 新，请先升级 Dbollo`)
  if (!Array.isArray(b.apps) || !Array.isArray(b.envs)) throw new Error('导出文件不完整')
  return b as Bundle
}

/** Counts what a file holds. */
export function summarize(b: Bundle) {
  let configs = 0, drafts = 0, keys = 0
  for (const a of b.apps) for (const e of a.envs) for (const c of e.clusters) for (const n of c.namespaces) {
    configs++
    if (n.draft) drafts++
    keys += n.release?.items.length ?? n.draft?.length ?? 0
  }
  return { apps: b.apps.length, envs: b.envs.length, configs, drafts, keys, secrets: b.secrets?.count ?? 0 }
}

export const actionName: Record<ImportActionType, [string, string]> = {
  create: ['新建', 'green'], update: ['更新', 'blue'], unchanged: ['不变', ''], skip: ['跳过', 'amber'], conflict: ['冲突', 'red'], error: ['错误', 'red'],
}
export const kindLabel: Record<ImportActionKind, string> = {
  env: '环境', app: '应用', namespace: '命名空间', cluster: '集群', member: '成员', policy: '发布窗口', config: '配置',
}

/** One line on the keys an import step touches, e.g. "+2 ~1 -0". */
export function keyDelta(a: ImportAction) {
  const n = (a.added?.length ?? 0) + (a.changed?.length ?? 0) + (a.removed?.length ?? 0)
  return n ? `+${a.added?.length ?? 0} ~${a.changed?.length ?? 0} -${a.removed?.length ?? 0}` : ''
}

/** Saves a bundle as a file in the browser. */
export function downloadBundle(b: Bundle, name: string) {
  const blob = new Blob([JSON.stringify(b, null, 2) + '\n'], { type: 'application/json' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = name
  document.body.appendChild(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export function exportFileName(b: Bundle) {
  const t = new Date(b.exportedAt)
  const pad = (n: number) => String(n).padStart(2, '0')
  const stamp = isNaN(t.getTime()) ? 'export' : `${t.getUTCFullYear()}${pad(t.getUTCMonth() + 1)}${pad(t.getUTCDate())}-${pad(t.getUTCHours())}${pad(t.getUTCMinutes())}${pad(t.getUTCSeconds())}`
  return `dbollo-export${b.apps.length === 1 ? '-' + b.apps[0].id : ''}-${stamp}.json`
}
