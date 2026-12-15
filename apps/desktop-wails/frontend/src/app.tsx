import { useQuery } from '@tanstack/react-query';
import { useEffect, useState } from 'react';
import { t } from '@/i18n';
import { api } from '@/lib/api.ts';
import { applyTheme } from '@/lib/theme.ts';
import { HomePage } from '@/pages/home.tsx';
import { SecretsPage } from '@/pages/secrets.tsx';
import { SettingsPage } from '@/pages/settings.tsx';

const pages = { home: HomePage, secrets: SecretsPage, settings: SettingsPage };
type PageName = keyof typeof pages;

export function App() {
  const [page, setPage] = useState<PageName>('home');
  const { data: settings } = useQuery({
    queryKey: ['settings'],
    queryFn: () => api.settings.get(),
  });
  useEffect(() => applyTheme(settings?.theme ?? 'system'), [settings?.theme]);
  const Page = pages[page];

  return (
    <div className="flex h-full select-none">
      <nav className="flex w-48 shrink-0 flex-col gap-1 border-r border-sidebar-border bg-sidebar p-3 text-sm text-sidebar-foreground">
        <div className="truncate px-3 py-2 font-semibold">{document.title}</div>
        {(Object.keys(pages) as PageName[]).map((name) => (
          <button
            key={name}
            type="button"
            aria-current={page === name ? 'page' : undefined}
            onClick={() => setPage(name)}
            className="rounded-md px-3 py-1.5 text-left hover:bg-sidebar-accent focus-visible:ring-1 focus-visible:ring-sidebar-ring focus-visible:outline-none aria-[current=page]:bg-sidebar-accent aria-[current=page]:font-medium"
          >
            {t(`nav.${name}`)}
          </button>
        ))}
      </nav>
      <main className="min-w-0 flex-1 overflow-y-auto p-6">
        <h1 className="mb-5 text-lg font-semibold">{t(`nav.${page}`)}</h1>
        <Page />
      </main>
    </div>
  );
}
