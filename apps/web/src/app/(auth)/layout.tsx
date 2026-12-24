import type { PropsWithChildren } from 'react';
import { Boxes, Languages, Layers, Shield } from 'lucide-react';
import { getMessages } from 'next-intl/server';
import { BrandLogo } from '@/components/ui/icons';
import { Toaster } from '@/components/ui/sonner';
import { LanguageSwitcher } from '@/components/common/locale-switcher';
import { CLIENT_MESSAGE_NAMESPACES } from '@/i18n/client-message-namespaces';
import { selectMessageNamespaces } from '@/i18n/message-selection';
import { RouteMessagesProvider } from '@/i18n/route-messages-provider';
import { getT } from '@/i18n/server';
import { QueryProvider } from '@/providers/query-provider';

const features = [
  { icon: Boxes, key: 'feature1' },
  { icon: Shield, key: 'feature2' },
  { icon: Layers, key: 'feature3' },
  { icon: Languages, key: 'feature4' },
] as const;

/**
 * Auth layout with enhanced decorative left panel
 */
export default async function AuthLayout({ children }: PropsWithChildren) {
  const [t, messages] = await Promise.all([getT('auth'), getMessages()]);
  const clientMessages = selectMessageNamespaces(
    messages,
    CLIENT_MESSAGE_NAMESPACES.auth
  );

  return (
    <div className="flex min-h-svh bg-background">
      {/* Decorative Left Panel */}
      <div className="hidden lg:flex lg:w-1/2 relative overflow-hidden bg-linear-to-br from-primary-from to-primary-to dark:from-card dark:to-panel">
        {/* Background Elements */}
        <div className="absolute inset-0">
          {/* Large gradient orbs */}
          <div className="absolute top-[-10%] left-[-5%] w-[50%] h-[50%] rounded-full bg-primary-foreground/10 dark:bg-foreground/10 blur-3xl" />
          <div className="absolute bottom-[-20%] right-[-10%] w-[60%] h-[60%] rounded-full bg-primary/30 dark:bg-brand/15 blur-3xl" />
          <div className="absolute top-[40%] left-[30%] w-[40%] h-[40%] rounded-full bg-primary-foreground/5 dark:bg-foreground/5 blur-2xl" />

          {/* Decorative circles */}
          <div className="absolute top-[15%] right-[20%] w-32 h-32 rounded-full border border-primary-foreground/10 dark:border-foreground/10" />
          <div className="absolute top-[18%] right-[22%] w-24 h-24 rounded-full border border-primary-foreground/5 dark:border-foreground/5" />
          <div className="absolute bottom-[25%] left-[10%] w-48 h-48 rounded-full border border-primary-foreground/10 dark:border-foreground/10" />
          <div className="absolute bottom-[28%] left-[12%] w-40 h-40 rounded-full border border-primary-foreground/5 dark:border-foreground/5" />

          {/* Floating dots */}
          <div className="absolute top-[30%] right-[15%] w-2 h-2 rounded-full bg-primary-foreground/30 dark:bg-foreground/30" />
        </div>

        {/* Grid Pattern Overlay */}
        <div
          className="absolute inset-0 opacity-[0.03]"
          style={{
            backgroundImage: `linear-gradient(var(--primary-foreground) 1px, transparent 1px), linear-gradient(90deg, var(--primary-foreground) 1px, transparent 1px)`,
            backgroundSize: '50px 50px',
          }}
        />

        {/* Content Container - Vertically centered */}
        <div className="relative z-10 flex flex-col justify-center h-full px-10 xl:px-16 text-primary-foreground dark:text-foreground">
          <BrandLogo size="lg" tone="panel" className="mb-10" />

          {/* Hero Text */}
          <div className="space-y-4 mb-10">
            <h1 className="text-3xl xl:text-4xl font-bold leading-tight">
              {t('heroTitle')}
            </h1>
            <p className="text-base xl:text-lg text-primary-foreground/85 dark:text-muted-foreground max-w-md leading-relaxed">
              {t('heroSubtitle')}
            </p>
          </div>

          {/* Features Grid */}
          <div className="grid grid-cols-2 gap-3 max-w-lg">
            {features.map(feature => {
              const IconComponent = feature.icon;
              return (
                <div
                  key={feature.key}
                  className="flex items-center gap-2.5 p-3 rounded-xl bg-primary-foreground/10 dark:bg-foreground/10 border border-primary-foreground/10 dark:border-foreground/10"
                >
                  <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary-foreground/15 dark:bg-foreground/15">
                    <IconComponent className="h-4 w-4" />
                  </div>
                  <span className="text-sm font-medium leading-tight">
                    {t(feature.key)}
                  </span>
                </div>
              );
            })}
          </div>
        </div>
      </div>

      {/* Right Panel - Form Area */}
      <RouteMessagesProvider additionalMessages={clientMessages}>
        <main className="flex-1 flex flex-col relative bg-background text-foreground">
          {/* Subtle gradient overlay for depth */}
          <div className="absolute inset-0 bg-gradient-to-br from-muted/30 via-transparent to-muted/20 pointer-events-none" />

          {/* Language Switcher */}
          <div className="absolute top-4 right-4 z-20">
            <LanguageSwitcher />
          </div>

          {/* Form Container */}
          <div className="relative flex-1 flex flex-col items-center justify-center p-6 md:p-8">
            {/* Mobile Logo */}
            <div className="lg:hidden mb-6 flex flex-col items-center space-y-3">
              <BrandLogo size="lg" />
              <p className="text-center text-sm text-muted-foreground max-w-xs">
                {t('heroSubtitle')}
              </p>
            </div>

            {/* Auth content */}
            <div className="w-full max-w-xs md:max-w-sm animate-in fade-in slide-in-from-bottom-4 duration-500">
              <QueryProvider>{children}</QueryProvider>
            </div>
          </div>
          
          {/* Footer */}
          <div className="relative shrink-0 py-5 text-center text-xs text-muted-foreground">
            {t('copyright', { year: new Date().getFullYear() })}
          </div>
        </main>
      </RouteMessagesProvider>
      <Toaster richColors position="top-right" />
    </div>
  );
}
