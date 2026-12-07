// Minimal JSON Schema support for generating action input forms from the
// schemas published by the daemon (inferred from Go types).

export interface JSONSchema {
  type?: string | string[]
  properties?: Record<string, JSONSchema>
  required?: string[]
  description?: string
  items?: JSONSchema
  enum?: unknown[]
  minimum?: number
  maximum?: number
  additionalProperties?: JSONSchema | boolean
  anyOf?: JSONSchema[]
  $ref?: string
}

export type FieldKind = 'string' | 'integer' | 'number' | 'boolean' | 'json'

export interface Field {
  name: string
  kind: FieldKind
  required: boolean
  description?: string
  enum?: string[]
  minimum?: number
  maximum?: number
}

function primaryType(s: JSONSchema): string | undefined {
  if (Array.isArray(s.type)) return s.type.find((t) => t !== 'null')
  return s.type
}

export function parseSchema(raw: unknown): JSONSchema {
  if (raw && typeof raw === 'object') return raw
  if (typeof raw === 'string') {
    let parsed: unknown
    try {
      parsed = JSON.parse(raw)
    } catch {
      return {}
    }
    if (parsed && typeof parsed === 'object') return parsed
  }
  return {}
}

export function fieldsOf(schema: JSONSchema): Field[] {
  const req = new Set(schema.required ?? [])
  return Object.entries(schema.properties ?? {}).map(([name, p]) => {
    const t = primaryType(p)
    const kind: FieldKind =
      t === 'string' || t === 'integer' || t === 'number' || t === 'boolean'
        ? t
        : 'json'
    const f: Field = { name, kind, required: req.has(name) }
    if (p.description) f.description = p.description
    if (p.enum) f.enum = p.enum.map(String)
    if (p.minimum !== undefined) f.minimum = p.minimum
    if (p.maximum !== undefined) f.maximum = p.maximum
    return f
  })
}

export type FormValues = Record<string, string | boolean>

/**
 * Converts raw form values into an action input. Empty optional fields are
 * omitted; numbers and JSON are parsed. Returns errors per field.
 */
export function buildInput(
  fields: Field[],
  values: FormValues
): { input: Record<string, unknown>; errors: Record<string, string> } {
  const input: Record<string, unknown> = {}
  const errors: Record<string, string> = {}
  for (const f of fields) {
    const v = values[f.name]
    if (f.kind === 'boolean') {
      if (v === true) input[f.name] = true
      else if (f.required) input[f.name] = false
      continue
    }
    const s = typeof v === 'string' ? v.trim() : ''
    if (s === '') {
      if (f.required) errors[f.name] = 'required'
      continue
    }
    if (f.kind === 'integer' || f.kind === 'number') {
      const n = Number(s)
      if (
        !Number.isFinite(n) ||
        (f.kind === 'integer' && !Number.isInteger(n))
      ) {
        errors[f.name] =
          f.kind === 'integer' ? 'must be an integer' : 'must be a number'
        continue
      }
      if (f.minimum !== undefined && n < f.minimum)
        errors[f.name] = `must be ≥ ${f.minimum}`
      else if (f.maximum !== undefined && n > f.maximum)
        errors[f.name] = `must be ≤ ${f.maximum}`
      else input[f.name] = n
    } else if (f.kind === 'json') {
      try {
        input[f.name] = JSON.parse(s)
      } catch {
        errors[f.name] = 'invalid JSON'
      }
    } else {
      input[f.name] = s
    }
  }
  return { input, errors }
}
