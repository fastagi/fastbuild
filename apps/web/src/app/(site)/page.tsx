import Link from 'next/link';
import type { LucideIcon } from 'lucide-react';
import {
  ArrowRight,
  Bell,
  Building2,
  FileCode2,
  FolderTree,
  HardDrive,
  KeyRound,
  ListChecks,
  MonitorCog,
  Route,
  ShieldCheck,
  UserRound,
  Wand2,
} from 'lucide-react';

import { Button } from '@/components/ui/button';
import { getT } from '@/i18n/server';
import { cn } from '@/utils';

const REPOSITORY_URL = 'https://github.com/fastagi/fastbuild';
const CONTRACT_PATH = 'packages/contracts/openapi.yaml';

/** Identifiers, commands, and paths are code, so they stay out of the translated messages. */
const terminalSteps = [
  { key: 'init', command: 'make init-project NAME="Acme" SLUG=acme' },
  { key: 'module', command: 'fastbuild make:module invoices --scope=organization' },
  { key: 'sync', command: 'make sync' },
  { key: 'verify', command: 'make verify-changed' },
  { key: 'dev', command: 'make dev' },
] as const;

const surfaces = [
  { key: 'api', path: 'api/', stack: 'Go · Gin · Wire · GORM' },
  { key: 'web', path: 'apps/web/', stack: 'Next.js 16 · React 19' },
  { key: 'admin', path: 'apps/admin/', stack: 'Vite 8 · TanStack Router' },
  { key: 'desktop', path: 'apps/desktop/', stack: 'Electron · React 19' },
  { key: 'mobile', path: 'apps/mobile/', stack: 'Expo · React Native' },
] as const;

const starterGroups: ReadonlyArray<{
  key: 'accounts' | 'access' | 'tenancy' | 'operator' | 'delivery' | 'platform';
  icon: LucideIcon;
  starters: readonly string[];
  optional: boolean;
}> = [
  { key: 'accounts', icon: UserRound, starters: ['user'], optional: false },
  { key: 'access', icon: KeyRound, starters: ['apikey', 'audit'], optional: false },
  { key: 'tenancy', icon: Building2, starters: ['organization', 'permission'], optional: true },
  { key: 'operator', icon: MonitorCog, starters: ['operator'], optional: true },
  { key: 'delivery', icon: Bell, starters: ['notification', 'webhook'], optional: true },
  { key: 'platform', icon: HardDrive, starters: ['asset', 'setting', 'usage'], optional: true },
];

const runtimeItems = [
  { key: 'workflows', command: 'workflow_runs' },
  { key: 'afterCommit', command: 'database.RunInTransaction' },
  { key: 'worker', command: 'fastbuild work' },
  { key: 'startup', command: 'fastbuild doctor' },
] as const;

const agentItems = [
  { key: 'routing', icon: Route },
  { key: 'generators', icon: Wand2 },
  { key: 'context', icon: FileCode2 },
  { key: 'guards', icon: ListChecks },
] as const;

const agentTree = [
  { depth: 0, name: 'AGENTS.md' },
  { depth: 0, name: 'CONTEXT.md' },
  { depth: 0, name: '.agents/skills/' },
  { depth: 1, name: 'core/' },
  { depth: 1, name: 'org/' },
  { depth: 1, name: 'domain/' },
  { depth: 0, name: 'api/AGENTS.md' },
  { depth: 0, name: 'apps/web/AGENTS.md' },
  { depth: 0, name: 'apps/admin/AGENTS.md' },
  { depth: 0, name: CONTRACT_PATH },
  { depth: 0, name: 'tools/guards/' },
] as const;

function SectionHeading({
  eyebrow,
  title,
  description,
  id,
}: {
  eyebrow: string;
  title: string;
  description: string;
  id: string;
}) {
  return (
    <div className="max-w-2xl">
      <p className="font-mono text-xs uppercase tracking-[0.18em] text-text-subtle">{eyebrow}</p>
      <h2 id={id} className="mt-3 text-3xl font-semibold tracking-tight text-balance md:text-4xl">
        {title}
      </h2>
      <p className="mt-4 text-base leading-relaxed text-text-muted text-pretty md:text-lg">
        {description}
      </p>
    </div>
  );
}

/** Public home page: what the scaffold contains, grounded in what the repository ships. */
export default async function HomePage() {
  const t = await getT('site');

  const facts = [
    { value: '5', label: t('hero.facts.surfaces') },
    { value: '11', label: t('hero.facts.starters') },
    { value: '4', label: t('hero.facts.database') },
  ];

  return (
    <div className="flex flex-col">
      {/* Hero */}
      <section aria-labelledby="hero-title" className="relative overflow-hidden border-b border-border">
        <div
          aria-hidden="true"
          className="pointer-events-none absolute inset-0 opacity-[0.05] [mask-image:radial-gradient(ellipse_at_top,black,transparent_70%)]"
          style={{
            backgroundImage:
              'linear-gradient(var(--foreground) 1px, transparent 1px), linear-gradient(90deg, var(--foreground) 1px, transparent 1px)',
            backgroundSize: '48px 48px',
          }}
        />
        <div className="container relative grid gap-12 py-16 md:py-24 lg:grid-cols-[minmax(0,1fr)_minmax(0,30rem)] lg:items-center lg:gap-16 lg:py-28">
          <div>
            <p className="font-mono text-xs uppercase tracking-[0.18em] text-text-subtle">
              {t('hero.eyebrow')}
            </p>
            <h1
              id="hero-title"
              className="mt-5 text-4xl font-semibold leading-[1.08] tracking-tight text-balance md:text-5xl lg:text-6xl"
            >
              {t('hero.titlePrefix')}
              <span className="block text-text-muted">{t('hero.titleAccent')}</span>
            </h1>
            <p className="mt-6 max-w-xl text-base leading-relaxed text-text-muted text-pretty md:text-lg">
              {t('hero.description')}
            </p>
            <div className="mt-9 flex flex-wrap items-center gap-3">
              <Button asChild size="lg" className="h-12 gap-2 px-7">
                <Link href="/register">
                  {t('hero.primaryAction')}
                  <ArrowRight aria-hidden="true" className="h-4 w-4" />
                </Link>
              </Button>
              <Button asChild variant="outline" size="lg" className="h-12 px-7">
                <a href={REPOSITORY_URL} target="_blank" rel="noopener noreferrer">
                  {t('cta.githubAction')}
                </a>
              </Button>
            </div>
            <dl className="mt-12 grid max-w-xl grid-cols-3 gap-6 border-t border-border pt-6">
              {facts.map((fact) => (
                <div key={fact.label} className="flex flex-col-reverse gap-1">
                  <dt className="text-xs leading-snug text-text-muted md:text-sm">{fact.label}</dt>
                  <dd className="font-mono text-3xl font-semibold tabular-nums tracking-tight">
                    {fact.value}
                  </dd>
                </div>
              ))}
            </dl>
          </div>

          <figure className="min-w-0 overflow-hidden rounded-xl border border-border bg-brand-panel text-brand-panel-foreground shadow-premium">
            <figcaption className="flex items-center gap-2 border-b border-brand-panel-foreground/15 px-4 py-3">
              <span aria-hidden="true" className="flex gap-1.5">
                <span className="h-2.5 w-2.5 rounded-full bg-brand-panel-foreground/25" />
                <span className="h-2.5 w-2.5 rounded-full bg-brand-panel-foreground/25" />
                <span className="h-2.5 w-2.5 rounded-full bg-brand-panel-foreground/25" />
              </span>
              <span className="ml-2 truncate text-xs text-brand-panel-foreground/70">
                {t('terminal.label')}
              </span>
            </figcaption>
            <ol className="space-y-4 overflow-x-auto p-5 font-mono text-[0.8125rem] leading-relaxed">
              {terminalSteps.map((step) => (
                <li key={step.key}>
                  <p className="whitespace-nowrap">
                    <span aria-hidden="true" className="mr-2 select-none text-brand-panel-foreground/50">
                      $
                    </span>
                    {step.command}
                  </p>
                  <p className="mt-0.5 whitespace-nowrap text-brand-panel-foreground/60">
                    <span aria-hidden="true" className="mr-2 select-none">
                      #
                    </span>
                    {t(`terminal.${step.key}`)}
                  </p>
                </li>
              ))}
            </ol>
          </figure>
        </div>
      </section>

      {/* Architecture */}
      <section aria-labelledby="surfaces-title" className="border-b border-border py-20 md:py-28">
        <div className="container">
          <SectionHeading
            id="surfaces-title"
            eyebrow={t('surfaces.eyebrow')}
            title={t('surfaces.title')}
            description={t('surfaces.description')}
          />

          <div className="mt-12 overflow-hidden rounded-xl border border-border bg-bg-surface">
            <ul className="grid sm:grid-cols-2 lg:grid-cols-5">
              {surfaces.map((surface) => (
                <li
                  key={surface.key}
                  className={cn(
                    'flex flex-col gap-3 border-b border-border p-6 last:border-b-0',
                    'sm:max-lg:odd:border-r sm:max-lg:last:col-span-2 sm:max-lg:last:border-r-0',
                    'lg:border-b-0 lg:border-r lg:last:border-r-0',
                  )}
                >
                  <p className="font-mono text-xs text-text-subtle">{surface.path}</p>
                  <h3 className="text-lg font-semibold tracking-tight">
                    {t(`surfaces.${surface.key}.name`)}
                  </h3>
                  <p className="text-sm leading-relaxed text-text-muted">
                    {t(`surfaces.${surface.key}.role`)}
                  </p>
                  <p className="mt-auto pt-2 font-mono text-xs text-text-subtle">{surface.stack}</p>
                </li>
              ))}
            </ul>
            <div className="flex flex-col gap-1 border-t border-border bg-bg-subtle px-6 py-4 sm:flex-row sm:items-center sm:justify-between sm:gap-6">
              <p className="flex items-center gap-2 text-sm text-text-muted">
                <ShieldCheck aria-hidden="true" className="h-4 w-4 shrink-0" />
                {t('surfaces.contract')}
              </p>
              <code className="font-mono text-xs text-text-main sm:text-sm">{CONTRACT_PATH}</code>
            </div>
          </div>
        </div>
      </section>

      {/* Starters */}
      <section aria-labelledby="features-title" className="border-b border-border bg-bg-subtle/40 py-20 md:py-28">
        <div className="container">
          <SectionHeading
            id="features-title"
            eyebrow={t('features.eyebrow')}
            title={t('features.title')}
            description={t('features.description')}
          />

          <ul className="mt-12 grid gap-px overflow-hidden rounded-xl border border-border bg-border md:grid-cols-2 lg:grid-cols-3">
            {starterGroups.map((group) => (
              <li key={group.key} className="flex flex-col gap-4 bg-bg-surface p-6 md:p-7">
                <div className="flex items-center justify-between gap-3">
                  <span className="flex h-10 w-10 items-center justify-center rounded-lg border border-border bg-bg-canvas">
                    <group.icon aria-hidden="true" className="h-5 w-5" />
                  </span>
                  <span
                    className={cn(
                      'rounded-full border px-2.5 py-0.5 text-xs',
                      group.optional
                        ? 'border-border text-text-muted'
                        : 'border-transparent bg-primary text-primary-foreground',
                    )}
                  >
                    {group.optional ? t('features.optionalTag') : t('features.defaultTag')}
                  </span>
                </div>
                <h3 className="text-lg font-semibold tracking-tight">
                  {t(`features.${group.key}.title`)}
                </h3>
                <p className="text-sm leading-relaxed text-text-muted">
                  {t(`features.${group.key}.description`)}
                </p>
                <ul className="mt-auto flex flex-wrap gap-1.5 pt-2">
                  {group.starters.map((starter) => (
                    <li
                      key={starter}
                      className="rounded-md bg-bg-subtle px-2 py-0.5 font-mono text-xs text-text-subtle"
                    >
                      {starter}
                    </li>
                  ))}
                </ul>
              </li>
            ))}
          </ul>
        </div>
      </section>

      {/* Runtime */}
      <section aria-labelledby="runtime-title" className="border-b border-border py-20 md:py-28">
        <div className="container grid gap-12 lg:grid-cols-[minmax(0,22rem)_minmax(0,1fr)] lg:gap-20">
          <SectionHeading
            id="runtime-title"
            eyebrow={t('runtime.eyebrow')}
            title={t('runtime.title')}
            description={t('runtime.description')}
          />
          <dl className="divide-y divide-border border-y border-border">
            {runtimeItems.map((item) => (
              <div
                key={item.key}
                className="grid gap-2 py-6 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-baseline sm:gap-x-8"
              >
                <dt className="text-lg font-semibold tracking-tight">
                  {t(`runtime.${item.key}.title`)}
                </dt>
                <code className="font-mono text-xs text-text-subtle sm:row-span-2 sm:text-right">
                  {item.command}
                </code>
                <dd className="text-sm leading-relaxed text-text-muted">
                  {t(`runtime.${item.key}.description`)}
                </dd>
              </div>
            ))}
          </dl>
        </div>
      </section>

      {/* Coding agents */}
      <section aria-labelledby="agents-title" className="border-b border-border bg-bg-subtle/40 py-20 md:py-28">
        <div className="container grid gap-12 lg:grid-cols-[minmax(0,1fr)_minmax(0,24rem)] lg:gap-16">
          <div>
            <SectionHeading
              id="agents-title"
              eyebrow={t('agents.eyebrow')}
              title={t('agents.title')}
              description={t('agents.description')}
            />
            <ul className="mt-10 grid gap-x-10 gap-y-8 sm:grid-cols-2">
              {agentItems.map((item) => (
                <li key={item.key} className="flex gap-4">
                  <item.icon aria-hidden="true" className="mt-0.5 h-5 w-5 shrink-0 text-text-subtle" />
                  <div>
                    <h3 className="font-semibold tracking-tight">{t(`agents.${item.key}.title`)}</h3>
                    <p className="mt-1.5 text-sm leading-relaxed text-text-muted">
                      {t(`agents.${item.key}.description`)}
                    </p>
                  </div>
                </li>
              ))}
            </ul>
          </div>

          <figure className="self-start overflow-hidden rounded-xl border border-border bg-bg-surface">
            <figcaption className="flex items-center gap-2 border-b border-border px-4 py-3 text-xs text-text-muted">
              <FolderTree aria-hidden="true" className="h-4 w-4" />
              {t('agents.treeLabel')}
            </figcaption>
            <ul className="space-y-1.5 overflow-x-auto p-5 font-mono text-[0.8125rem]">
              {agentTree.map((entry) => (
                <li
                  key={`${entry.depth}:${entry.name}`}
                  className={cn(
                    'whitespace-nowrap',
                    entry.depth === 0 ? 'text-text-main' : 'ml-4 border-l border-border pl-4 text-text-muted',
                  )}
                >
                  {entry.name}
                </li>
              ))}
            </ul>
          </figure>
        </div>
      </section>

      {/* Call to action */}
      <section aria-labelledby="cta-title" className="bg-brand-panel py-20 text-brand-panel-foreground md:py-24">
        <div className="container flex flex-col gap-8 lg:flex-row lg:items-end lg:justify-between">
          <div className="max-w-2xl">
            <h2 id="cta-title" className="text-3xl font-semibold tracking-tight text-balance md:text-4xl">
              {t('cta.title')}
            </h2>
            <p className="mt-4 text-brand-panel-foreground/80 text-pretty md:text-lg">
              {t('cta.description')}
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-3">
            <Button
              asChild
              size="lg"
              variant="secondary"
              className="h-12 gap-2 bg-brand-panel-action px-7 text-brand-panel-action-foreground hover:bg-brand-panel-action/90 focus-visible:ring-brand-panel-foreground! focus-visible:ring-offset-2! focus-visible:ring-offset-brand-panel!"
            >
              <Link href="/register">
                {t('hero.primaryAction')}
                <ArrowRight aria-hidden="true" className="h-4 w-4" />
              </Link>
            </Button>
            <Button
              asChild
              size="lg"
              variant="outline"
              className="h-12 border-brand-panel-foreground/40 bg-transparent px-7 text-brand-panel-foreground hover:bg-brand-panel-foreground/10 hover:text-brand-panel-foreground focus-visible:ring-brand-panel-foreground! dark:border-brand-panel-foreground/40 dark:bg-transparent dark:hover:bg-brand-panel-foreground/10"
            >
              <Link href="/console">{t('hero.secondaryAction')}</Link>
            </Button>
          </div>
        </div>
      </section>
    </div>
  );
}
