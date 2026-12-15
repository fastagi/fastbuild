const systemDark = window.matchMedia('(prefers-color-scheme: dark)');
let current = 'system';

function render() {
  const dark = current === 'dark' || (current === 'system' && systemDark.matches);
  document.documentElement.classList.toggle('dark', dark);
  document.documentElement.style.colorScheme = dark ? 'dark' : 'light';
}

systemDark.addEventListener('change', render);

export function applyTheme(theme: string) {
  current = theme;
  render();
}
