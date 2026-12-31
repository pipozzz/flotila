// Event types of the event log (GET /api/events) and how they look.
export const alertTypes = ['node_down', 'service_down', 'crash_loop', 'memory_high', 'disk_high', 'error_rate', 'latency_high', 'check_down', 'cert_expiring', 'slo_fast_burn', 'slo_slow_burn', 'budget', 'cost_anomaly', 'volume_high', 'quota_exceeded', 'db_wraparound', 'db_connections', 'db_long_transaction', 'db_replication_lag', 'cron_missed', 'cron_slow', 'backup_check_failed', 'backup_anomaly', 'dns_record_failed', 'job_drift', 'domain_expiring', 'domain_status', 'capacity_low', 'storage_down', 'storage_degraded', 'log_match', 'metric']

export const eventGroups = [
  { label: 'Changes', types: ['audit'] },
  { label: 'Deploys and builds', types: ['deploy_succeeded', 'deploy_failed', 'deploy_rolled_back', 'build_succeeded', 'build_failed', 'build_skipped', 'base_image_updated', 'release_failed', 'deploy_scheduled', 'scheduled_deploy_done', 'scheduled_deploy_failed'] },
  { label: 'Rollouts and watches', types: ['rollout_succeeded', 'rollout_failed', 'update_available', 'pipeline_promoted', 'pipeline_held'] },
  { label: 'Approvals', types: ['approval_requested', 'approval_partial', 'approval_decided', 'admin_approval_requested', 'admin_approval_decided'] },
  { label: 'Access', types: ['access_requested', 'access_decided', 'access_break_glass', 'access_review_due', 'root_token_used', 'admin_approval_bypassed', 'lockdown_enabled', 'lockdown_lifted', 'announcement_created', 'terminal_session', 'file_copy'] },
  { label: 'Security', types: ['suspicious_activity', 'token_new_address', 'vulnerabilities_found', 'secrets_found', 'hardening_changed', 'network_isolation_changed', 'job_drift', 'job_drift_restored', 'job_drift_accepted'] },
  { label: 'Jobs', types: ['backup_failed', 'cron_failed', 'drill_succeeded', 'drill_failed', 'db_maintenance_failed', 'db_refreshed', 'db_refresh_failed', 'db_imported', 'db_import_failed', 'db_updated', 'db_update_failed'] },
  { label: 'Apps and databases', types: ['app_sleep', 'app_wake', 'app_paused', 'app_resumed', 'volume_moved', 'volume_move_failed', 'db_failover', 'db_moved', 'db_move_failed', 'db_update_available', 'template_update_available', 'dns_records_changed'] },
  { label: 'Cluster', types: ['node_maintenance', 'backup_key_rotation_started', 'backup_key_rotated', 'backup_key_rotation_failed', 'audit_stream_failed'] },
  { label: 'Alerts', types: alertTypes },
]
export const eventTypes = eventGroups.flatMap((g) => g.types)

export const eventLabel = (t) => (t === 'audit' ? 'Change' : t.replace(/_/g, ' ').replace(/^./, (c) => c.toUpperCase()))

// Tone of a type (or of one event: a resolved alert is good news).
export function eventTone(t, e) {
  if (t === 'audit') return e && e.status >= 400 ? 'text-bad bg-bad/10' : 'text-muted bg-surface-2'
  if (alertTypes.includes(t)) return e?.resolved ? 'text-ok bg-ok/10' : 'text-warn bg-warn/10'
  if (t.endsWith('_failed')) return 'text-bad bg-bad/10'
  if (t === 'approval_requested' || t === 'approval_partial' || t === 'admin_approval_requested') return 'text-info bg-info/10'
  if (t === 'admin_approval_decided') return /: (rejected|failed|expired)/.test(e?.detail ?? '') ? 'text-warn bg-warn/10' : 'text-ok bg-ok/10'
  if (t === 'approval_decided') return /: (rejected|failed|expired)/.test(e?.detail ?? '') ? 'text-warn bg-warn/10' : 'text-ok bg-ok/10'
  if (t === 'access_requested') return 'text-info bg-info/10'
  if (t === 'access_break_glass' || t === 'root_token_used' || t === 'lockdown_enabled' || t === 'admin_approval_bypassed' || t === 'suspicious_activity') return 'text-bad bg-bad/10'
  if (t === 'token_new_address') return 'text-warn bg-warn/10'
  if (t === 'access_decided') return / rejected by /.test(e?.detail ?? '') ? 'text-warn bg-warn/10' : 'text-ok bg-ok/10'
  if (t === 'terminal_session' || t === 'file_copy') return /not recorded|recording failed/.test(e?.detail ?? '') ? 'text-warn bg-warn/10' : 'text-muted bg-surface-2'
  if (t === 'update_available' || t === 'deploy_scheduled') return 'text-info bg-info/10'
  if (t === 'scheduled_deploy_done') return / waits for approval /.test(e?.detail ?? '') ? 'text-warn bg-warn/10' : 'text-ok bg-ok/10'
  if (t === 'build_skipped') return 'text-muted bg-surface-2'
  if (t === 'pipeline_held') return 'text-warn bg-warn/10'
  if (t === 'vulnerabilities_found' || t === 'secrets_found') return 'text-bad bg-bad/10'
  if (t === 'node_maintenance') return / did not start: /.test(e?.detail ?? '') ? 'text-bad bg-bad/10' : 'text-info bg-info/10'
  return 'text-ok bg-ok/10'
}

export const eventIcon = (t) =>
  t === 'audit' ? 'settings' : alertTypes.includes(t) ? 'alert' : t.startsWith('build') ? 'hammer' : t.startsWith('rollout') || t.startsWith('pipeline') ? 'rollout' : t === 'deploy_scheduled' || t.startsWith('scheduled_deploy') ? 'clock'
    : t.startsWith('deploy') || t === 'release_failed' ? 'rocket' : t === 'update_available' ? 'download' : t === 'vulnerabilities_found' ? 'shield' : t.startsWith('approval') ? 'check' : t.startsWith('access') ? 'key' : t === 'terminal_session' ? 'terminal' : t === 'file_copy' ? 'download' : 'clock'
