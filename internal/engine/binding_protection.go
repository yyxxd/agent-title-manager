package engine

// 旧绑定的锁只跟随同一账户。Pi 的 scope 指向文件，账户目录没有核实前继续拒写。
// 由外层以 old.registry_id 限定宿主，未知结果的发送屏障仍覆盖整个宿主。
const bindingProtection = `FROM session_registration_bindings old
 JOIN session_registry parent ON parent.id=old.registry_id
 JOIN session_registration_bindings active ON active.registry_id=parent.id
 AND active.generation=parent.generation AND active.ended_at IS NULL
 JOIN ingress_observations own ON own.agent=parent.agent AND own.session_id=old.native_id AND own.scope=old.scope
 JOIN sessions prior ON prior.agent=own.agent AND prior.session_id=own.session_id
 WHERE old.ended_at IS NOT NULL AND (prior.manual=1 OR prior.protection_reason<>'')
 AND (old.scope=active.scope OR (parent.agent='pi' AND
 (old.pi_account='' OR active.pi_account='' OR old.pi_account=active.pi_account)))`
