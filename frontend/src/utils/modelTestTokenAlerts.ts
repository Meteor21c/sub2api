import type { AdminModelTestJob } from '@/api/modelTests'

export interface ModelTestTokenAlert {
  reference: number
  ratio: number
}

// Calibrated against the fixed scheduled pelican prompt + default Codex instructions
// (11 matching probes on five accounts). Recheck if either prompt changes.
const calibratedInputs = new Map([['pelican:gpt-6.3-astra', 1568]])
const alertRatio = 1.5

function compareInput(input: number, reference?: number): ModelTestTokenAlert | undefined {
  if (!reference || !Number.isSafeInteger(input) || input < reference * alertRatio) return
  return { reference, ratio: input / reference }
}

export function calibratedTokenAlert(kind: string, model: string, input: number) {
  return compareInput(input, calibratedInputs.get(`${kind}:${model.trim().toLowerCase()}`))
}

function cohort(job: AdminModelTestJob) {
  return `${job.test_kind}:${job.model.trim().toLowerCase()}`
}

// A fixed prompt should have repeatable input. Output length, elapsed time, and
// the name of the selected account are not evidence of inflated usage.
export function modelTestTokenAlerts(jobs: AdminModelTestJob[]): Map<string, ModelTestTokenAlert> {
  const eligible = jobs.filter(job =>
    job.source === 'scheduled' && job.status === 'succeeded' && job.model.trim() &&
    Number.isSafeInteger(job.input_tokens) && job.input_tokens > 0 &&
    Number.isSafeInteger(job.output_tokens) && job.output_tokens > 0
  )
  const references = new Map(calibratedInputs)
  const samples = new Map<string, Map<number, Set<number>>>()
  for (const job of eligible) {
    const key = cohort(job)
    if (calibratedInputs.has(key) || !job.upstream_account_id) continue
    const inputs = samples.get(key) ?? new Map<number, Set<number>>()
    const accounts = inputs.get(job.input_tokens) ?? new Set<number>()
    accounts.add(job.upstream_account_id)
    inputs.set(job.input_tokens, accounts)
    samples.set(key, inputs)
  }
  // For other models and questions, require independent channels to agree.
  // Do not pick an arbitrary baseline if equally supported counts disagree.
  for (const [key, inputs] of samples) {
    const [first, second] = [...inputs].sort((a, b) => b[1].size - a[1].size)
    if (first && first[1].size >= 2 && first[1].size !== second?.[1].size) {
      references.set(key, first[0])
    }
  }

  const alerts = new Map<string, ModelTestTokenAlert>()
  for (const job of eligible) {
    const alert = compareInput(job.input_tokens, references.get(cohort(job)))
    if (alert) alerts.set(job.id, alert)
  }
  return alerts
}
