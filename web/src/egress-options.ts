import type {RuleNode} from './api'
export type EgressOption={value:string;name:string;kind:'node'|'group'|'direct';hint?:string;serverCount?:number;strategy?:string}
export const egressValue=(node=0,group=0)=>group?`group:${group}`:`node:${node}`
export function splitEgress(value:string){const [kind,id]=value.split(':');return {egress_node_id:kind==='node'?Number(id)||0:0,egress_group_id:kind==='group'?Number(id)||0:0}}
export function egressChoices(nodes: RuleNode[], ingress: number, protocol: string): EgressOption[] {
  const entry = nodes.find(node => node.id === ingress)
  const choices: EgressOption[] = []
  if (entry?.allow_direct) {
    choices.push({ value: egressValue(), name: '#0 不使用隧道，直接转发', kind: 'direct',
      hint: entry.ingress_multiplier != null ? `${Number(entry.ingress_multiplier)} 倍` : undefined })
  }
  for (const node of nodes) {
    if (node.id === ingress || !node.tunnel_exit_enabled || !node.allowed_ingress_ids.includes(ingress)) continue
    if (protocol !== 'udp' && node.tunnel_protocol.endsWith('_udp')) continue
    const multiplier = Math.round((Number(entry?.ingress_multiplier ?? 1) + Number(node.egress_multiplier ?? 0)) * 10000) / 10000
    choices.push({
      value: egressValue(node.id), name: node.name, kind: 'node',
      serverCount: node.server_count ?? 1, strategy: node.server_strategy,
      hint: node.egress_multiplier != null ? `${multiplier} 倍` : undefined,
    })
  }
  return choices
}
