import test from 'node:test'
import assert from 'node:assert/strict'
import {protocolDefaults,nodeTLSConfig,nodeSecurityInput,applyNodeSecurity,applyNodeTransport,nodeTransportInput,switchNodeTransport,transportSwitchMemory,transportHoldsUDPSocket} from '../web/src/node-protocol.ts'

test('old node configurations receive independent QUIC padding defaults',()=>{
 const a=nodeTLSConfig({server_name:'example.test'}),b=nodeTLSConfig(null)
 assert.equal(a.quic_padding.enabled,false)
 a.quic_padding.max_padding=320
 assert.notEqual(a.quic_padding.max_padding,b.quic_padding.max_padding)
})

test('security edits are isolated until saved and survive changing transport',()=>{
 const form=protocolDefaults()
 form.tunnel_transport='h3';form.tunnel_security='tls'
 const edit=nodeSecurityInput(form)
 edit.tls.quic_padding.enabled=true;edit.tls.quic_padding.max_padding=320
 assert.equal(form.tls.quic_padding.enabled,false)
 applyNodeSecurity(form,edit)
 assert.equal(form.tls.quic_padding.max_padding,320)
 const transport=nodeTransportInput(form);transport.tunnel_transport='raw_tcp'
 applyNodeTransport(form,transport)
 assert.equal(form.tls.quic_padding.enabled,true)
 assert.equal(form.tls.padding_enabled,false)
})

test('Mux transport edits are isolated and survive hidden transport/security choices',()=>{
 const form=protocolDefaults();const draft=nodeTransportInput(form)
 draft.mux.enabled=true;draft.mux.max_streams=48;draft.mux.max_connections=0
 assert.equal(form.mux.enabled,false)
 applyNodeTransport(form,draft)
 assert.equal(form.mux.enabled,true);assert.equal(form.mux.max_streams,48)
 draft.mux.max_streams=7;assert.equal(form.mux.max_streams,48)
 const next=nodeTransportInput(form);next.tunnel_transport='h3';applyNodeTransport(form,next)
 assert.equal(form.mux.enabled,true);assert.equal(form.tunnel_security,'tls')
 const security=nodeSecurityInput(form);applyNodeSecurity(form,security);assert.equal(form.mux.max_streams,48)
 const back=nodeTransportInput(form);back.tunnel_transport='raw_udp';applyNodeTransport(form,back);assert.equal(form.mux.max_connections,0)
})
test('switching to HTTP/3 forces TLS and drops the UDP tunnel protocol',()=>{
 const form=protocolDefaults()
 form.tunnel_transport='raw_tcp';form.tunnel_security='none';form.tunnel_udp_protocol='plain_udp'
 const memory=transportSwitchMemory(form)
 const notes=switchNodeTransport(form,'h3',memory)
 assert.equal(form.tunnel_transport,'h3')
 assert.equal(form.tunnel_security,'tls')
 assert.equal(form.tunnel_udp_protocol,'')
 assert.equal(form.tls.fingerprint,'off')
 assert.equal(memory.udpProtocol,'plain_udp')
 assert.ok(notes.some(note=>note.includes('UDP 隧道协议')))
})

test('switching HTTP/3 to raw UDP keeps DTLS but warns about TCP rules',()=>{
 const form=protocolDefaults()
 form.tunnel_transport='h3';form.tunnel_security='tls'
 const memory=transportSwitchMemory(form)
 const notes=switchNodeTransport(form,'raw_udp',memory)
 assert.equal(form.tunnel_security,'tls')
 assert.ok(notes.some(note=>note.includes('TCP 规则需另配传输')))
})

test('a remembered UDP tunnel protocol returns when the transport can carry it',()=>{
 const form=protocolDefaults()
 form.tunnel_transport='raw_tcp';form.tunnel_udp_protocol='random_udp'
 const memory=transportSwitchMemory(form)
 switchNodeTransport(form,'h3',memory)
 assert.equal(form.tunnel_udp_protocol,'')
 const notes=switchNodeTransport(form,'raw_tcp',memory)
 assert.equal(form.tunnel_udp_protocol,'random_udp')
 assert.ok(notes.some(note=>note.includes('random_udp')))
})

test('transport switching clears Brutal and Mux when the target ignores them',()=>{
 const form=protocolDefaults()
 form.tunnel_transport='h3';form.tunnel_security='tls';form.brutal_enabled=true;form.mux.enabled=true
 const notes=switchNodeTransport(form,'h2',transportSwitchMemory(form))
 assert.equal(form.brutal_enabled,false)
 assert.equal(form.mux.enabled,false)
 assert.equal(notes.length,2)
})

test('raw UDP and HTTP/3 both count as holding the UDP socket',()=>{
 assert.equal(transportHoldsUDPSocket('raw_udp'),true)
 assert.equal(transportHoldsUDPSocket('h3'),true)
 assert.equal(transportHoldsUDPSocket('raw_tcp'),false)
 assert.equal(transportHoldsUDPSocket('h2'),false)
})
