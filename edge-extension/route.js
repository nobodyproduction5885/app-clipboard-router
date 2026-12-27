// Routing hints for opt-in tab-change tracking. Native validation is authoritative.
export async function digest(text) {
  const bytes = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text));
  return [...new Uint8Array(bytes)].map(x => x.toString(16).padStart(2, '0')).join('');
}
export async function route(raw) {
  if (typeof raw !== 'string' || raw.length > 4096 || /[\u0000-\u001f\u007f\\]/u.test(raw)) {
    throw new Error('A normal saved HTTPS conversation is required.');
  }
  // URL() silently resolves dot segments; reject those inputs before it does so.
  const rawPath = raw.replace(/^https:\/\/[^/]+/u, '').split(/[?#]/u)[0];
  if (/%2f|%5c/iu.test(rawPath) || rawPath.split('/').some(s => ['.', '..'].includes(s.replace(/%2e/giu, '.')))) {
    throw new Error('Ambiguous URL path; capture was refused.');
  }
  const u = new URL(raw);
  if (u.protocol !== 'https:' || u.username || u.password || u.port || u.hostname.endsWith('.')) {
    throw new Error('Only standard HTTPS URLs without embedded credentials are supported.');
  }
  let canonical = u.origin + u.pathname;
  let display = canonical;
  if (u.origin === 'https://chatgpt.com') {
    const m = u.pathname.match(/(?:^|\/)c\/([a-zA-Z0-9-]{8,160})\/?$/u);
    if (!m) throw new Error('Open a saved conversation, not a new-chat or project landing page.');
    canonical = `${u.origin}/c/${m[1]}`;
    display = canonical;
  } else if (u.search || u.hash) {
    canonical += '|opaque:' + await digest(u.search.slice(1) + '\0' + u.hash.slice(1));
    display += ' [query/fragment fingerprinted]';
  }
  return {canonical, display, fingerprint: await digest(canonical)};
}
export async function sameContext(a, b) {
  return a.profile === b.profile && a.session === b.session && a.tab === b.tab &&
    (await route(a.url)).canonical === (await route(b.url)).canonical;
}
