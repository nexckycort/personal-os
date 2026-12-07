import { describe, expect, it } from 'vitest'
import { buildInput, fieldsOf, parseSchema } from './schema'

// Shape produced by github.com/google/jsonschema-go for an action input.
const schema = parseSchema({
  type: 'object',
  properties: {
    volume: { type: 'integer', description: 'volume percent, 0-150' },
    device: { type: 'string' },
    input: { type: 'boolean' },
    progress: { type: ['null', 'number'] },
    tags: { type: ['null', 'array'], items: { type: 'string' } },
  },
  required: ['volume'],
  additionalProperties: { not: {} },
})

describe('schema forms', () => {
  it('derives fields', () => {
    const f = fieldsOf(schema)
    expect(f.map((x) => [x.name, x.kind, x.required])).toEqual([
      ['volume', 'integer', true],
      ['device', 'string', false],
      ['input', 'boolean', false],
      ['progress', 'number', false],
      ['tags', 'json', false],
    ])
  })
  it('builds typed input and omits empty optionals', () => {
    const { input, errors } = buildInput(fieldsOf(schema), {
      volume: '30',
      device: '',
      input: true,
      tags: '["a"]',
    })
    expect(errors).toEqual({})
    expect(input).toEqual({ volume: 30, input: true, tags: ['a'] })
  })
  it('reports validation errors', () => {
    const { errors } = buildInput(fieldsOf(schema), {
      volume: '3.5',
      tags: '{',
    })
    expect(errors.volume).toMatch(/integer/)
    expect(errors.tags).toMatch(/JSON/)
    expect(buildInput(fieldsOf(schema), {}).errors.volume).toBe('required')
  })
})
