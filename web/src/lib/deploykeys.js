// Git over SSH with per-app deploy keys (#832): what an SSH repository
// address looks like, and where each git host takes a deploy key.

// isSSHRepo: git@host:org/repo.git or ssh://[user@]host[:port]/path
// (the server checks the details: app.ParseSSHRepo).
export function isSSHRepo(repo) {
  if (repo.startsWith('ssh://')) return true
  return !repo.includes('://') && /^[^@/:\s]+@[^/:\s[\]]+:\S+$/.test(repo)
}

// sshHost is the host of an SSH repository address ('' when not one).
export function sshHost(repo) {
  if (!isSSHRepo(repo)) return ''
  const m = repo.startsWith('ssh://') ? repo.slice(6).split('/')[0].replace(/^[^@]*@/, '').replace(/:\d+$/, '').replace(/^\[|\]$/g, '') : repo.split('@')[1].split(':')[0]
  return m.toLowerCase()
}

// deployKeySteps: where the git host of repo takes the public key.
export function deployKeySteps(repo) {
  const h = sshHost(repo)
  if (h === 'github.com') return { host: 'GitHub', steps: 'Repository → Settings → Deploy keys → Add deploy key (leave "Allow write access" off).' }
  if (h === 'gitlab.com' || h.startsWith('gitlab.')) return { host: 'GitLab', steps: 'Project → Settings → Repository → Deploy keys → Add new key (read-only).' }
  if (h === 'bitbucket.org') return { host: 'Bitbucket', steps: 'Repository settings → Security → Access keys → Add key.' }
  if (h === 'ssh.dev.azure.com' || h.endsWith('.visualstudio.com')) return { host: 'Azure DevOps', steps: 'User settings → SSH public keys → New key (Azure DevOps keys belong to a user: use a service account with read access).' }
  if (h.startsWith('gitea.') || h.startsWith('forgejo.') || h === 'codeberg.org') return { host: 'Gitea/Forgejo', steps: 'Repository → Settings → Deploy keys → Add deploy key (read-only).' }
  return { host: 'your git server', steps: "Add it as a read-only deploy key in the repository's settings, or to the git user's ~/.ssh/authorized_keys on a plain git server." }
}
