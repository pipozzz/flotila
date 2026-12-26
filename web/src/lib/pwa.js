// The install hint's choice (#833), apart from the browser so
// test/ui/pwa.test.mjs can check it: what Account → Install as an app says.
//
//   installed: running as the installed app (display-mode standalone)
//   prompt:    the browser offered an install prompt (beforeinstallprompt)
//   ios:       Safari on iPhone/iPad: Share → Add to Home Screen
//   menu:      another browser: its menu's Install or Add to Home screen
//   insecure:  not over https (or localhost): browsers do not install it
export function installHint({ standalone, prompt, ua = '', secure = true }) {
  if (standalone) return 'installed'
  if (prompt) return 'prompt'
  if (!secure) return 'insecure'
  if (/iPhone|iPad|iPod/.test(ua) || (/Macintosh/.test(ua) && /Mobile\//.test(ua))) return 'ios'
  return 'menu'
}
