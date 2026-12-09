import type {NodeInput,TunnelTLS,TunnelMux,UDPOverTCP} from './api'
export const nodeTLSDefaults = ():TunnelTLS => ({quic_padding:{enabled:false,max_padding:1400,burst_bytes:8192,bytes_per_second:8192},padding_enabled:false,padding_scheme:[],server_name:'',client_sni:'',fingerprint:'off',certificate_mode:'self_signed',certificate:'',private_key:'',root_ca:'',host:'',fallback_url:'',path:'/api/stream',public_port:0,pool_size:2,stream_window_mib:16,connection_window_mib:64,max_streams:256,site_title:'Welcome',acme_email:'',acme_directory:'https://acme-v02.api.letsencrypt.org/directory',acme_root_ca:'',http_challenge_port:80,dns_provider:'cloudflare',dns_credentials:{} as Record<string,string>})
export function nodeTLSConfig(input?:Partial<TunnelTLS>|null):TunnelTLS{const defaults=nodeTLSDefaults();return {...defaults,...input,quic_padding:{...defaults.quic_padding,...input?.quic_padding}}}
export const nodeMuxDefaults=():TunnelMux=>({enabled:false,max_connections:0,max_streams:128,idle_timeout_seconds:60})
export const nodeUDPOverTCPDefaults=():UDPOverTCP=>({enabled:false,host:'',port:8443,token:'',tls:false,server_name:'',insecure:false,fallback_direct:true})
export function nodeUDPOverTCPConfig(input?:Partial<UDPOverTCP>|null):UDPOverTCP{return {...nodeUDPOverTCPDefaults(),...input}}
export type NodeProtocolsInput = {mux:TunnelMux;udp_over_tcp?:UDPOverTCP;tunnel_udp_protocol?:string}&Pick<NodeInput,'client_tcp_brutal_enabled'|'bandwidth_up_mbps'|'bandwidth_down_mbps'|'brutal_enabled'|'ingress_multiplier'|'egress_multiplier'|'random'|'tls'|'ingress_enabled'|'deny_udp_ingress_creation'|'allow_direct'|'tunnel_exit_enabled'|'tunnel_protocol'|'tunnel_transport'|'tunnel_security'|'tunnel_listen_host'|'tunnel_listen_port'|'tunnel_public_host'|'allowed_ingress_ids'>
export const protocolDefaults = ():NodeProtocolsInput => ({mux:nodeMuxDefaults(),udp_over_tcp:nodeUDPOverTCPDefaults(),bandwidth_up_mbps:0,bandwidth_down_mbps:0,brutal_enabled:false,client_tcp_brutal_enabled:false,ingress_multiplier:'1',egress_multiplier:'0',random:{cipher:'chacha20-poly1305',key:''},tls:nodeTLSDefaults(),ingress_enabled:true,deny_udp_ingress_creation:false,allow_direct:true,tunnel_exit_enabled:false,tunnel_protocol:'plain_tcp',tunnel_udp_protocol:'',tunnel_transport:'raw_tcp',tunnel_security:'none',tunnel_listen_host:'0.0.0.0',tunnel_listen_port:0,tunnel_public_host:'',allowed_ingress_ids:[]})
const transportFields=['host','path','pool_size','stream_window_mib','connection_window_mib','max_streams'] as const
export type NodeTransportInput={mux?:TunnelMux;udp_over_tcp?:UDPOverTCP;tunnel_udp_protocol?:string;tunnel_transport:string;tunnel_security?:string;brutal_enabled?:boolean;tls:Pick<TunnelTLS,typeof transportFields[number]>}
export function nodeTransportInput(form:NodeProtocolsInput):NodeTransportInput{
 return {mux:JSON.parse(JSON.stringify(form.mux||nodeMuxDefaults())),udp_over_tcp:JSON.parse(JSON.stringify(form.udp_over_tcp||nodeUDPOverTCPDefaults())),tunnel_udp_protocol:form.tunnel_udp_protocol||'',tunnel_transport:form.tunnel_transport,tunnel_security:form.tunnel_transport==='h3'?'tls':form.tunnel_security,brutal_enabled:form.brutal_enabled,tls:Object.fromEntries(transportFields.map(key=>[key,form.tls[key]])) as NodeTransportInput['tls']}
}
export function applyNodeTransport(form:NodeProtocolsInput,input:NodeTransportInput){form.mux={...nodeMuxDefaults(),...input.mux};if(input.udp_over_tcp)form.udp_over_tcp=nodeUDPOverTCPConfig(input.udp_over_tcp);form.tunnel_udp_protocol=input.tunnel_udp_protocol||'';form.tunnel_transport=input.tunnel_transport;if(input.tunnel_security)form.tunnel_security=input.tunnel_security;form.brutal_enabled=input.brutal_enabled;Object.assign(form.tls,input.tls);if(form.tunnel_transport==='h3'){form.tunnel_security='tls';form.tls.fingerprint='off'}}
const securityFields=['quic_padding','padding_enabled','padding_scheme','server_name','client_sni','fingerprint','certificate_mode','certificate','private_key','root_ca','fallback_url','site_title','acme_email','acme_directory','acme_root_ca','http_challenge_port','dns_provider','dns_credentials'] as const
export type NodeSecurityInput={tunnel_security:string;random:{cipher:string;key:string};tls:Pick<TunnelTLS,typeof securityFields[number]>}
export function nodeSecurityInput(form:NodeProtocolsInput):NodeSecurityInput{
 return JSON.parse(JSON.stringify({tunnel_security:form.tunnel_security,random:form.random||{cipher:'chacha20-poly1305',key:''},tls:Object.fromEntries(securityFields.map(key=>[key,form.tls[key]]))}))
}
export function applyNodeSecurity(form:NodeProtocolsInput,input:NodeSecurityInput){form.tunnel_security=form.tunnel_transport==='h3'?'tls':input.tunnel_security;form.random={...input.random};Object.assign(form.tls,input.tls)}
// --- transport switching -------------------------------------------------
// A node binds one UDP socket: a raw UDP tunnel owns it, and so does HTTP/3.
// Every other combination is free, so switching transport has to normalise the
// fields that the new transport ignores instead of leaving them behind.
export const udpSocketTransports=['raw_udp','h3'] as const
const transportSecurities:Record<string,readonly string[]>={raw_tcp:['none','tls','random'],h2:['none','tls','random'],raw_udp:['none','tls','random'],h3:['tls']}
const udpTunnelProtocols=['plain_udp','dtls_udp','random_udp']
export function transportHoldsUDPSocket(transport:string):boolean{return (udpSocketTransports as readonly string[]).includes(transport)}
export function transportSupportsBrutal(transport:string):boolean{return transport==='h3'||transport==='raw_udp'}
export function transportSupportsMux(transport:string):boolean{return transport==='raw_tcp'||transport==='raw_udp'}
// Remembers a UDP tunnel protocol across transports that cannot carry one, so
// switching h3 → h2 → h2 does not silently lose the configured listener.
export type TransportSwitchMemory={udpProtocol:string}
export function transportSwitchMemory(form:NodeProtocolsInput):TransportSwitchMemory{
 return {udpProtocol:transportHoldsUDPSocket(form.tunnel_transport)?'':(form.tunnel_udp_protocol||'')}
}
// Applies a transport change in place and reports every field it had to alter.
export function switchNodeTransport(form:NodeProtocolsInput,next:string,memory:TransportSwitchMemory):string[]{
 const notes:string[]=[]
 if(form.tunnel_transport===next)return notes
 if(form.tunnel_udp_protocol&&udpTunnelProtocols.includes(form.tunnel_udp_protocol))memory.udpProtocol=form.tunnel_udp_protocol
 const previous=form.tunnel_transport
 form.tunnel_transport=next
 const allowed=transportSecurities[next]||['none']
 if(!allowed.includes(form.tunnel_security)){
  const fallback=next==='h3'?'tls':'none'
  notes.push(`安全方式 ${form.tunnel_security} 不适用于 ${next}，已改为 ${fallback}`)
  form.tunnel_security=fallback
 }
 if(next==='h3'&&form.tunnel_security!=='tls'){form.tunnel_security='tls';notes.push('HTTP/3 固定使用 TLS 1.3，已切换安全方式')}
 if(next==='h3')form.tls.fingerprint='off'
 if(transportHoldsUDPSocket(next)){
  if(form.tunnel_udp_protocol){form.tunnel_udp_protocol='';notes.push(`${next} 已占用 UDP 端口，已清空 UDP 隧道协议`)}
 }else if(!form.tunnel_udp_protocol&&memory.udpProtocol){
  form.tunnel_udp_protocol=memory.udpProtocol
  notes.push(`已恢复此前的 UDP 隧道协议 ${memory.udpProtocol}`)
 }
 if(!transportSupportsBrutal(next)&&form.brutal_enabled){form.brutal_enabled=false;notes.push('该传输不支持 Brutal，已关闭')}
 if(!transportSupportsMux(next)&&form.mux.enabled){form.mux.enabled=false;notes.push('该传输不使用 Mux，已关闭')}
 if(previous==='h3'&&next==='raw_udp'&&form.tunnel_security==='tls')notes.push('HTTP/3 改为 raw(udp) 后只承载 UDP，TCP 规则需另配传输')
 return notes
}
export function nodeDNSCredentials(form:NodeProtocolsInput,text:string){
 if(form.tunnel_security!=='tls'||form.tls.certificate_mode!=='acme_dns')return form.tls.dns_credentials
 const value:unknown=JSON.parse(text)
 if(!value||typeof value!=='object'||Array.isArray(value))throw new Error('DNS 凭据须为 JSON 对象')
 return value as Record<string,string>
}
