import { PageHeader, Panel } from '../components/ui'

// The conversational agent interface (Codex) is roadmap Phase 8. It must use
// only interfaces officially supported by the installed agent, so nothing is
// faked here.
export function AgentPage() {
  return (
    <div>
      <PageHeader title='Agent' />
      <Panel>
        <p className='text-xs text-muted'>
          The conversational agent interface is not implemented yet (roadmap
          Phase 8). Agents can already use Personal OS through MCP:{' '}
          <code className='rounded bg-panel-2 px-1 font-mono text-fg'>
            pc mcp serve
          </code>
          ; see <code className='font-mono text-fg'>pc mcp config</code>.
        </p>
      </Panel>
    </div>
  )
}
