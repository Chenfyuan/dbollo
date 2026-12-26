// Thin typed client for the Dbollo management API.

export interface Me { user: string; display: string; admin: boolean; agent?: boolean; source?: string; mustChangePassword?: boolean }
/** Sign-in methods for the login page. source on a user is the single sign-on provider id. */
export interface AuthProvider { id: string; type: 'oidc' | 'oauth2' | 'cas' | 'ldap'; name: string; redirect: boolean }
export interface AuthMethods { passwordLogin: 'all' | 'admins' | 'off'; providers: AuthProvider[] }
export interface Env { name: string; description: string; protected: boolean }
export type ClientAuthMode = 'off' | 'warn' | 'enforce'
/** clientAuth is true when clientAuthEffective is enforce; clientAuthEffective is clientAuthMode raised to the server-wide minimum. */
export interface App { id: string; name: string; description: string; owner: string; clientAuth: boolean; clientAuthMode: ClientAuthMode; clientAuthEffective: ClientAuthMode; anonymousClients: number; createdAt: string; role?: string; namespaces: number; envRoles?: Record<string, string> }
export interface ClientAuthPolicy { default: ClientAuthMode; min: ClientAuthMode }
export interface Namespace { app: string; name: string; format: Format; description: string; schema: string; requireApproval: boolean; createdAt: string; public?: boolean; linkApp?: string }
export type Format = 'properties' | 'json' | 'yaml' | 'text' | 'prompt' | 'model-route'
/** Item formats are edited key by key; the others keep one document under `content`. */
export const isItemFormat = (f: string) => f === 'properties' || f === 'prompt'
export interface Scope { app: string; env: string; cluster: string; namespace: string }
export interface SecretExpiry { scope: Scope; key: string; expiresAt?: string; remindDays: number; rotatedAt?: string; rotatedBy?: string; state: 'ok' | 'expiring' | 'expired'; daysLeft: number }
export interface KeyChange { releaseId: number; version: number; kind: Release['kind']; title: string; type: 'added' | 'modified' | 'deleted'; old?: string; new?: string; secret?: boolean; by: string; at: string; approvedBy?: string; requestId?: number }
export interface Explanation { key: string; format: string; found: boolean; value?: string; secret?: boolean; summary: string; source?: string; layers: { app: string; cluster: string; releaseId: number; version: number; has: boolean; fallback?: boolean }[]; notes: string[]; history: KeyChange[] }
export interface Item { key: string; value: string; comment: string; secret: boolean; updatedBy: string; updatedAt: string; expiry?: SecretExpiry }
export interface Change { key: string; type: 'added' | 'modified' | 'deleted'; old?: string; new?: string; secret?: boolean }
export interface Issue { path: string; message: string }
export interface Release { id: number; scope: Scope; version: number; title: string; comment: string; kind: 'publish' | 'gray' | 'rollback' | 'promote'; checksum: string; sourceId?: number; createdBy: string; createdAt: string; keys: number; head?: boolean; text?: string; secrets?: string[] }
export interface GrayRules { ips: string[]; labels: string[]; percent: number }
export interface Gray { id: number; status: string; rules: GrayRules; releaseId: number; version: number; createdBy: string; createdAt: string; updatedAt: string; instances: number }
export interface ChangeRequest { id: number; scope: Scope; title: string; description: string; status: 'open' | 'approved' | 'rejected' | 'closed' | 'stale'; author: string; reviewer: string; reviewComment: string; baseReleaseId?: number; releaseId?: number; gray?: GrayRules; createdAt: string; updatedAt: string; changes?: Change[]; canReview: boolean; scheduledAt?: string; grayStrategy?: string; scheduleId?: number }
export interface ReleaseTag { name: string; releaseId: number; version: number; comment: string; updatedBy: string; updatedAt: string }
export interface State { tags?: ReleaseTag[]; namespace: Namespace; scope: Scope; role: string; items: Item[]; head: Release | null; changes: Change[]; issues: Issue[]; gray: Gray | null; pendingRequest: ChangeRequest | null; instances: number; fallback: boolean; releases: number; envProtected: boolean; link?: LinkLayer; consumers?: string[]; schedule?: Schedule; gate?: Gate; rollout?: Rollout }
export interface Instance { id: string; ip: string; labels: string[]; releaseId: number; version: number; gray: boolean; watching: boolean; anonymous: boolean; lastSeen: string }
export interface Member { username: string; display: string; role: string; envRoles: Record<string, string>; disabled?: boolean }
export interface User { username: string; display: string; admin: boolean; source?: string; createdAt: string; disabled?: boolean; locked?: boolean; lockedUntil?: string; mustChangePassword?: boolean; lastLoginAt?: string }
export interface Token { id: number; app: string; name: string; prefix: string; scope: string; env: string; createdBy: string; createdAt: string; lastUsedAt: string; token?: string }
export interface Webhook { id: number; app: string; url: string; secret?: string; enabled: boolean; createdAt: string; lastStatus: string }
export type DeliveryStatus = 'pending' | 'sent' | 'failed' | 'cancelled'
export interface WebhookDelivery { id: number; hookId: number; hookUrl: string; event: string; status: DeliveryStatus; attempts: number; maxAttempts: number; nextAt?: string; lastStatus: string; responseCode: number; error?: string; payload?: any; createdAt: string; updatedAt: string }
export interface AuditEntry { id: number; ts: string; actor: string; action: string; app: string; env: string; cluster: string; namespace: string; detail: any }
export interface Overview { apps: number; namespaces: number; releasesToday: number; openRequests: number; activeGrays: number; onlineInstances: number; watchers: number; clientAuth: ClientAuthPolicy; appsWithoutAuth: number; anonymousInstances: number }
export interface SearchHit { scope: Scope; key: string; value: string; secret: boolean }
export interface CompareRow { key: string; left: string; right: string; inLeft: boolean; inRight: boolean; same: boolean; secret: boolean }
export interface PublishResult { release?: Release; request?: ChangeRequest; schedule?: Schedule }
export interface LinkLayer { app: string; cluster: string; head: Release | null; items: Item[]; overridden: string[]; schema: string }
export interface PublicNamespace extends Namespace { appName: string; links: string[] }
export interface Window { days: number[]; start: string; end: string }
export interface ReleasePolicy { app: string; env: string; tz: string; windows: Window[]; updatedBy: string; updatedAt: string }
export interface Freeze { id: number; app: string; env: string; startAt: string; endAt: string; reason: string; createdBy: string; createdAt: string; cancelledBy?: string; active: boolean }
export interface Gate { open: boolean; kind?: 'window' | 'freeze'; message?: string; freeze?: Freeze; nextOpen?: string; canOverride: boolean }
export type ScheduleStatus = 'pending' | 'running' | 'done' | 'failed' | 'stale' | 'cancelled'
export interface Schedule { id: number; scope: Scope; status: ScheduleStatus; runAt: string; title: string; comment: string; gray?: GrayRules; grayStrategy: string; baseReleaseId?: number; requestId?: number; releaseId?: number; message: string; createdBy: string; createdAt: string; updatedAt: string; changes?: Change[]; canCancel: boolean }
// Metric gate (1.4): checks evaluated while a gray release runs, and the
// automatic rollout that raises the gray step by step.
export interface MetricCheck { name: string; query: string; op: '<' | '<=' | '>' | '>='; threshold: number }
export interface MetricGate { app: string; env: string; namespace: string; enabled: boolean; source: string; checks: MetricCheck[]; alerts: boolean; interval: number; failAfter: number; onFail: 'abort' | 'pause'; unknownTimeout: number; steps: number[]; observe: number; minPasses: number; updatedBy?: string; updatedAt?: string }
export type GateResult = 'pass' | 'fail' | 'unknown'
export interface CheckResult { name: string; op?: string; threshold: number; value?: number; result: GateResult; error?: string }
export interface GateEval { id?: number; rolloutId?: number; at: string; result: GateResult; checks: CheckResult[]; alerts?: string[]; action?: string; message?: string; grayInstances: number }
export type RolloutStatus = 'running' | 'paused' | 'succeeded' | 'aborted' | 'ended'
export interface Rollout { id: number; scope: Scope; grayId: number; releaseId: number; version: number; mode: 'watch' | 'auto'; status: RolloutStatus; steps: number[]; step: number; percent: number; observe: number; minPasses: number; passes: number; fails: number; stepStartedAt: string; nextStepAt?: string; unknownSince?: string; lastEvalAt?: string; lastResult: GateResult | ''; message: string; createdBy: string; createdAt: string; updatedAt: string }
export interface RolloutState { gate: MetricGate; sources: { name: string; kind: string }[]; rollout: Rollout | null; evals: GateEval[]; canEdit: boolean; canDrive: boolean }
// Override lets an owner (or an admin, for a global freeze) publish outside a
// release window or during a freeze; the reason goes into the audit log.
export interface Override { emergency?: boolean; emergencyReason?: string }

export class ApiError extends Error {
  constructor(public status: number, message: string, public issues: Issue[] = [], public gate?: Gate) { super(message) }
}

let onUnauthorized: () => void = () => {}
export function setUnauthorizedHandler(fn: () => void) { onUnauthorized = fn }

export async function api<T = any>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    headers: body !== undefined ? { 'Content-Type': 'application/json' } : undefined,
    body: body !== undefined ? JSON.stringify(body) : undefined,
    credentials: 'same-origin',
  })
  const text = await res.text()
  let data: any = null
  try { data = text ? JSON.parse(text) : null } catch { data = text }
  if (!res.ok) {
    if (res.status === 401 && path !== '/api/login' && !path.startsWith('/api/auth/')) onUnauthorized()
    throw new ApiError(res.status, data?.error || `请求失败 (${res.status})`, data?.issues || [], data?.gate)
  }
  return data as T
}

export const get = <T = any>(p: string) => api<T>('GET', p)
export const post = <T = any>(p: string, b: unknown = {}) => api<T>('POST', p, b)
export const put = <T = any>(p: string, b: unknown = {}) => api<T>('PUT', p, b)
export const del = <T = any>(p: string) => api<T>('DELETE', p)

const e = encodeURIComponent
export function nsPath(s: { app: string; env: string; cluster: string; namespace: string }) {
  return `/api/apps/${e(s.app)}/envs/${e(s.env)}/clusters/${e(s.cluster)}/namespaces/${e(s.namespace)}`
}
export { e as enc }
