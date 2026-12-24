import { PropsWithChildren } from 'react';
import Link from 'next/link';
import { SiteHeaderNav } from '@/components/features/site/site-header-nav';
import { ThemeToggle } from '@/components/theme-toggle';
import { Logo } from '@/components/ui/icons';
import { getT } from '@/i18n/server';

/**
 * Site layout for public pages
 * Unified design language with Auth and Console
 */
export default async function SiteLayout({ children }: PropsWithChildren) {
  const t = await getT('site');

  return (
    <div className="flex min-h-screen flex-col bg-background">
      {/* Navigation bar - unified with Console header style */}
      <header className="sticky top-0 z-50 border-b border-border/50 bg-card/80 backdrop-blur-md">
        <div className="container flex h-16 items-center justify-between">
          <div className="flex items-center gap-8">
            {/* Logo */}
            <Link href="/" className="flex items-center gap-2.5 group">
              <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-primary text-primary-foreground transition-transform group-hover:scale-105">
                <Logo aria-hidden="true" className="h-5 w-5" />
              </div>
              <span className="text-xl font-bold tracking-tight">FastBuild</span>
            </Link>

            {/* Navigation links - only valid ones */}
            <nav className="hidden md:flex items-center gap-1">
              <Link 
                href="/" 
                className="px-3 py-2 text-sm font-medium text-muted-foreground rounded-lg transition-colors hover:text-primary hover:bg-muted/50"
              >
                {t('nav.home')}
              </Link>
              <Link 
                href="/console" 
                className="px-3 py-2 text-sm font-medium text-muted-foreground rounded-lg transition-colors hover:text-primary hover:bg-muted/50"
              >
                {t('nav.console')}
              </Link>
            </nav>
          </div>

          {/* Right side actions */}
          <div className="flex items-center gap-2">
            <ThemeToggle />
            <SiteHeaderNav />
          </div>
        </div>
      </header>

      {/* Main content area */}
      <main className="flex-1">
        {children}
      </main>

      {/* Simplified Footer */}
      <footer className="border-t border-border/50 bg-card/50">
        <div className="container py-8">
          <div className="flex flex-col items-center justify-between gap-4 md:flex-row">
            {/* Brand */}
            <div className="flex items-center gap-2">
              <div className="flex h-6 w-6 items-center justify-center rounded-md bg-primary text-primary-foreground">
                <svg
                  xmlns="http://www.w3.org/2000/svg"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="2"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                  className="h-3.5 w-3.5"
                >
                  <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10" />
                </svg>
              </div>
              <span className="text-sm font-medium">FastBuild</span>
              <span className="text-sm text-muted-foreground">
                {t('footer.tagline')}
              </span>
            </div>

            {/* Links & Copyright */}
            <div className="flex items-center gap-6 text-sm text-muted-foreground">
              <a 
                href="https://github.com/fastagi/fastbuild"
                target="_blank"
                rel="noopener noreferrer"
                className="hover:text-primary transition-colors"
              >
                GitHub
              </a>
              <span>{t('footer.copyright', { year: new Date().getFullYear() })}</span>
            </div>
          </div>
        </div>
      </footer>
    </div>
  );
}
