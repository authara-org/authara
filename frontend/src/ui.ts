export function showRedirecting() {
  document.documentElement.classList.add("is-redirecting");
}

export function hideRedirecting() {
  document.documentElement.classList.remove("is-redirecting");
}

export function hostedSignInAudience(destination: string) {
  const target = new URL(destination, window.location.origin);
  if (target.origin === window.location.origin) {
    if (/^\/auth\/admin(?:\/|$)/.test(target.pathname)) return "admin";
    if (/^\/auth\/operator(?:\/|$)/.test(target.pathname)) return "operator";
  }
  return "app";
}
