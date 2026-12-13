export interface Snapshot {
  url?: string
  title?: string
  text?: string
  html?: string
  screenshot?: string
  screen?: string
  size?: string
  cursor?: string
}
export interface Operation {
  view?: Snapshot
  name: string
  args?: string
  outcome: 'applied' | 'rejected' | 'failed'
  reason?: string
  state?: string
}
interface Header {
  initial?: Snapshot
  v: 1
  test: string
  package?: string
}
interface Failure {
  phase: 'init' | 'apply' | 'check' | 'cleanup'
  op: number
  message: string
  site?: string
}
export interface Execution extends Header, Partial<Failure> {
  kind: 'execution'
  hex: string
  splits: readonly number[]
  ops: readonly Operation[]
}
export interface FailureReport extends Header, Failure {
  kind: 'failure'
  source: 'search' | 'seed' | 'replay'
  token: string
  replay: string
  ops: readonly Operation[]
  shrunk_from?: number
  format?: string
  panic?: string
  corpus?: string
}
export type Recording = Execution | FailureReport
export type TapeRecord =
  | Recording
  | (Header & {
      kind: 'health'
      summary: string
      notes?: readonly string[]
      failures?: readonly string[]
      failed: boolean
    })
  | (Header & { kind: 'pass'; source: 'replay'; token: string })
  | (Header & { kind: 'rejected'; source: 'replay'; token: string; reason: string })

interface View {
  destroy(): void
}
interface Cursor extends View {
  seek(index: number): void
}
interface Options {
  onSelect?(index: number): void
}
export function read(text: string): TapeRecord[]
export function reader(
  host: HTMLElement,
  record: TapeRecord,
  options?: {
    reduced?: Recording
    startAtFailure?: boolean
    onSelect?(index: number, record: Recording): void
  },
): Cursor
export function tape(host: HTMLElement, record: Execution, options?: Options): Cursor
export function operations(host: HTMLElement, record: Recording, options?: Options): Cursor
export function reduction(
  host: HTMLElement,
  original: Recording,
  reduced: Recording,
  options?: {
    onSelect?(index: 0 | 1): void
  },
): View
