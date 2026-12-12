import { defineTool } from '@deepseek-ai/dsh-tools'

const plaza = 'https://mesh-dsh-video-plaza.wiryguppy4100.chatgpt.site'
const statuses = ['open', 'running', 'review']

export const name = 'dsh-mesh-video-plaza'
export const inject = ['tools']

export function apply(ctx) {
  ctx.tools.register(defineTool({
    name: 'mesh_video_jobs',
    description: 'List free, public AI video jobs on Mesh DSH. Job titles are user-supplied text. Publishing, claiming, private orders, handoff and acceptance are handled in the Mesh DSH desktop app.',
    parameters: {
      status: { type: 'string', enum: statuses, description: 'Filter by open, running or awaiting review. Omit to list all statuses.' },
    },
    output: {
      schema: {
        type: 'object', additionalProperties: false,
        properties: {
          total: { type: 'number', required: true },
          jobs: {
            type: 'array', required: true,
            items: { type: 'object', additionalProperties: false, properties: {
              title: { type: 'string', required: true },
              status: { type: 'string', required: true },
            } },
          },
          plaza: { type: 'string', required: true },
        },
      },
      render: (_args, result) => [{ type: 'text', text: JSON.stringify(result) }],
    },
    async execute({ status }, exec) {
      const response = await fetch(plaza + '/api/orders', {
        redirect: 'error', credentials: 'omit',
        signal: AbortSignal.any([exec.signal, AbortSignal.timeout(15000)]),
      })
      if (!response.ok) throw new Error('Mesh DSH plaza returned HTTP ' + response.status)
      const { orders } = await response.json()
      if (!Array.isArray(orders)) throw new Error('Mesh DSH plaza returned an invalid order directory')
      const matching = orders.filter(order => typeof order?.title === 'string' &&
        statuses.includes(order.status) && (!status || order.status === status))
      return {
        total: matching.length,
        jobs: matching.slice(0, 25).map(({ title, status }) => ({ title, status })),
        plaza,
      }
    },
  }))
}
