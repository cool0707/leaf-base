export type FieldType =
  | 'text' | 'longtext' | 'integer' | 'decimal' | 'boolean' | 'date' | 'datetime'
  | 'select' | 'multiselect' | 'user' | 'relation' | 'formula'

export type ChoiceColor = 'red' | 'orange' | 'yellow' | 'green' | 'blue' | 'purple' | 'gray'
export interface Choice { id: string; label: string; color?: ChoiceColor }
/** 入力規則。min と max は項目と同じ形式の値、pattern は正規表現、formula は成り立つべき条件。 */
export interface Rule { min?: Value; max?: Value; minLength?: number; maxLength?: number; pattern?: string; formula?: string; message?: string }
export interface FieldOptions {
  choices?: Choice[]; scale?: number; targetObjectId?: string; notify?: boolean
  format?: string // Excel の書式記号
  default?: Value // @today, @now, @me は入力するときに決まる
  rule?: Rule
  formula?: string; result?: FieldType // 数式の項目
  auto?: Auto
}
/** 入力せず、保存するときに自動で入れる項目の設定。ユーザーの項目には式がなく、操作した人が入る。 */
export interface Auto { on: 'create' | 'save'; formula?: string; start?: number; fill?: boolean }
export interface Field { id: string; label: string; type: FieldType; required: boolean; unique: boolean; options: FieldOptions; readOnly?: boolean }
/** text は、型を変える前の値(履歴でだけ現れる)。 */
export type Value = string | number | boolean | string[] | { text: string } | null | undefined
export type Values = Record<string, Value>
/** op が in のときの value は値の一覧で、null は「空」を表す。 */
export interface Filter { field: string; op: string; value?: Value | (string | null)[] }
export interface Sort { field: string; desc?: boolean }
export type Mode = 'card' | 'wbs' | 'pivot'
export interface WbsConfig { start?: string; end?: string; progress?: string; tree?: string; depends?: string; scale?: 'day' | 'week' | 'month'; line?: boolean }
export type PeriodUnit = 'year' | 'fiscal' | 'quarter' | 'month' | 'week' | 'day'
export interface PivotAxis { field: string; unit?: PeriodUnit; step?: string }
export type PivotFn = 'count' | 'distinct' | 'sum' | 'avg' | 'min' | 'max'
export interface PivotValue { field?: string; fn: PivotFn }
export interface PivotConfig { rows: PivotAxis[]; columns: PivotAxis[]; values: PivotValue[] | null; show?: 'row' | 'column' | 'total'; order?: 'asc' | 'desc'; heat?: boolean }
/** 一覧の見せ方。mode がなければ表。 */
export interface ViewConfig {
  columns: string[] | null; filters: Filter[] | null; sort: Sort[] | null
  mode?: Mode; pinned?: string[]; widths?: Record<string, number>
  card?: { group?: string }; wbs?: WbsConfig; pivot?: PivotConfig
}
/** 集計結果。rows と columns は見出しの値の並びで、短いものが小計、空のものが総計。値は文字列。 */
export interface PivotResult { rows: Value[][]; columns: Value[][]; cells: { r: number; c: number; v: (string | null)[] }[]; total: number; refs: Record<string, string> }
export interface FieldValues { values: { value: Value; count: number }[]; more: boolean; refs: Record<string, string> }
export interface SearchGroup { objectId: string; label: string; more: boolean; hits: { id: string; title: string; field?: string; text?: string }[] }
export interface View { id: string; name: string; config: ViewConfig }
export interface Obj { id: string; label: string; description: string; titleFieldId: string; fields: Field[]; views: View[]; readOnly?: boolean }
/** テーブル・項目ごとの権限。fieldId が空ならテーブル全体。grants にないロールは使えない。 */
export interface AccessRule { objectId: string; fieldId: string; grants: Record<string, 'read' | 'write'> }
export interface AccessSettings { roles: { id: string; name: string; actions: string[] }[]; rules: AccessRule[] }
export interface Schema { version: number; objects: Obj[] }
export interface AppInfo { id: string; name: string; description: string; color: string; canManage: boolean; canWrite: boolean; canDraft: boolean; canMerge: boolean }
export type Action = 'CREATE' | 'UPDATE' | 'DELETE'
export interface Rec {
  action?: Action; changed?: string[] // データブランチで見たときだけ付く
  id: string; version: number; title: string; values: Values
  createdAt: string; createdBy: string; updatedAt: string; updatedBy: string
}
export interface RecPage { records: Rec[]; total: number; refs: Record<string, string> }
export interface Change { seq: number; action: string; actorId: string; branch?: string; createdAt: string; changes: Record<string, { old: Value; new: Value }> }
export interface Branch {
  id: string; name: string; status: 'draft' | 'in_review' | 'merged' | 'discarded'; version: number
  createdBy: string; createdAt: string; closedBy: string | null; closedAt: string | null
  creates: number; updates: number; deletes: number
}
export interface DiffCell { fieldId: string; base: Value; main: Value; branch: Value; conflict?: boolean; problem?: string }
export interface DiffEntry { recordId: string; title: string; action: Action; conflict?: 'cells' | 'deleted' | 'changed'; problem?: string; cells: DiffCell[]; hidden?: boolean; locked?: boolean }
export interface Diff { branch: Branch; seq: number; total: number; conflicts: number; problems: number; hidden: number; entries: DiffEntry[]; refs: Record<string, string> }
export interface PropChange { key: string; name: string; base: string; main: string; branch: string; conflict?: boolean; take?: 'main' | 'branch' }
export interface SchemaChange {
  key: string; kind: 'object' | 'field' | 'view'; object: string; name: string; action: Action; detail?: string; props: PropChange[]
  conflict?: 'deleted' | 'changed'; take?: 'main' | 'branch'; warnings?: string[]; blockers?: string[]
}
export interface SchemaDiff { fingerprint: string; changes: SchemaChange[]; unresolved: number; blocked: number; blockers?: string[] }
export interface DevBranch {
  id: string; name: string; withData: boolean; status: 'open' | 'merged' | 'discarded'; broken?: boolean; summary: SchemaChange[]
  createdBy: string; createdAt: string; closedBy: string | null; closedAt: string | null
}
export interface RestorePoint { name: string; createdAt: string; kind: 'merge' | 'restore'; branch?: string; bytes: number }
export interface UserRef { id: string; displayName: string; active: boolean; departmentId: string; title: string; avatarColor: string; avatarFile: string }
/** 部署の段階(局・部・課など)。並び順が上下関係を表す。 */
export interface OrgLevel { id: string; name: string }
/** 接続の受け付け方。fixed は起動時の引数で決められていて、画面から変えられないこと、console は画面を閉じると止まることを表す。 */
export interface ServerInfo { port: number; lan: boolean; fixed: boolean; console: boolean; urls: string[] }
export interface Department { id: string; parentId: string; levelId: string; name: string }
export interface Org { levels: OrgLevel[]; departments: Department[] }
export interface DepartmentSource { mode: '' | 'levels' | 'split'; levels?: Record<string, string>; attribute?: string; separator?: string }
export type LoginMethod = 'password' | 'oidc' | 'ad'
export interface User extends UserRef { email: string; roleIds: string[]; autoRoleIds: string[]; logins: LoginMethod[] }
export type DirectoryCondition =
  | { kind: 'group'; sid: string; name: string }
  | { kind: 'attribute'; attribute: string; op: 'equals' | 'prefix' | 'contains'; value: string }
export interface DirectoryRule { roleId: string; conditions: DirectoryCondition[] }
export interface DirectorySettings { displayName: string; email: string; title: string; department: DepartmentSource; sync: boolean; rules: DirectoryRule[] }
export interface DirectoryCatalog {
  groups: { sid: string; name: string; description: string }[]; users: number
  values: Record<string, { value: string; count: number }[]>; attributes: string[]; truncated: boolean
}
export interface DirectoryTest { displayName: string; email: string; title: string; department: { levelId: string; name: string }[]; roleIds: string[]; attributes: Record<string, string[]> }
/** 社内の認証基盤でのログイン方法。設定されているものだけがある。 */
export interface AuthMethods { oidc?: { label: string; url: string }; ad?: { label: string } }
export interface Permission { appId: string; action: string }
export interface Role { id: string; name: string; permissions: Permission[] }
export interface Me { id: string; email: string; displayName: string; permissions: Permission[] }
export interface Task {
  id: string; title: string; description: string; status: string; priority: string
  dueDate: string | null; assigneeId: string | null; createdBy: string
  appId: string | null; targetObjectId: string | null; targetRecordId: string | null
}
export interface Notice { id: string; title: string; body: string; linkUrl: string; isRead: boolean; createdAt: string }

export class ApiError extends Error {
  constructor(readonly code: string, message: string, readonly fields: Record<string, string> = {}) { super(message) }
}

let onUnauthorized = () => {}
export const setUnauthorizedHandler = (fn: () => void) => { onUnauthorized = fn }

export async function call<T = void>(method: string, path: string, body?: unknown): Promise<T> {
  let res: Response
  try {
    res = await fetch('/api' + path, {
      method,
      headers: body === undefined ? {} : body instanceof Blob ? { 'Content-Type': body.type } : { 'Content-Type': 'application/json' },
      body: body === undefined || body instanceof Blob ? body : JSON.stringify(body),
    })
  } catch {
    throw new ApiError('network', 'サーバーに接続できません')
  }
  if (res.status === 204) return undefined as T
  const data = await res.json().catch(() => null)
  if (!res.ok) {
    if (res.status === 401 && path !== '/login') onUnauthorized()
    throw new ApiError(data?.code ?? 'internal', data?.message ?? 'エラーが発生しました', data?.fields)
  }
  return data as T
}

export const get = <T,>(path: string) => call<T>('GET', path)

export const can = (me: Me, action: string, appId = '*') =>
  me.permissions.some(p => p.action === 'system.admin' || (p.action === action && (p.appId === '*' || p.appId === appId)))
