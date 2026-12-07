const messages = {
  nav: {
    home: 'Home',
    console: 'Console',
  },
  footer: {
    tagline: 'Full-stack scaffold for the AI era',
    copyright: '© {year} FastBuild. All rights reserved.',
  },
  hero: {
    eyebrow: 'Open-source full-stack scaffold',
    titlePrefix: 'Write the product.',
    titleAccent: 'The platform is already here.',
    description:
      'FastBuild is a Go API, a Next.js app, an Admin Console, and desktop and mobile clients that share one HTTP contract. Accounts, tenants, permissions, audit, background work, and CI work on day one.',
    primaryAction: 'Get started',
    secondaryAction: 'View console',
    facts: {
      surfaces: 'deployable apps, one contract',
      starters: 'business starters, eight optional',
      database: 'PostgreSQL versions tested in CI',
    },
  },
  terminal: {
    label: 'From an empty folder to a running stack',
    init: 'name the project once',
    module: 'scaffold a tenant-scoped module',
    sync: 'regenerate the Wire graph and contract types',
    verify: 'run only the checks this change needs',
    dev: 'PostgreSQL, API, Web, and Admin are up',
  },
  surfaces: {
    eyebrow: 'Architecture',
    title: 'Five apps. One contract.',
    description:
      'Each app deploys on its own and never imports another. They meet at an OpenAPI 3.1 contract that generates the TypeScript types, checks the Go routes, and blocks breaking changes in CI.',
    contract: 'The contract every app is checked against',
    api: {
      name: 'API',
      role: 'Modular monolith with starters you switch on, migrations, and a worker.',
    },
    web: {
      name: 'Web',
      role: 'Customer-facing app with SSR and server-owned session handling.',
    },
    admin: {
      name: 'Admin Console',
      role: 'Operator console that ships as static files to any CDN.',
    },
    desktop: {
      name: 'Desktop',
      role: 'Native client that keeps its tokens in the OS keychain.',
    },
    mobile: {
      name: 'Mobile',
      role: 'iOS and Android client that keeps its tokens in secure storage.',
    },
  },
  features: {
    eyebrow: 'Starters',
    title: 'The parts every product rebuilds',
    description:
      'Three starters are on by default. Switch the others on when the product needs them, so a small app carries no tenancy or integration code it does not use.',
    defaultTag: 'default',
    optionalTag: 'optional',
    accounts: {
      title: 'Accounts and sign-in',
      description:
        'Registration, password reset, revocable sessions with idle and absolute expiry, TOTP with recovery codes, OIDC single sign-on, and rotating token pairs for native clients.',
    },
    access: {
      title: 'API keys and audit',
      description:
        'User-owned keys stored only as hashes with exact scopes, and an audit trail of every write with structured change details and bounded retention.',
    },
    tenancy: {
      title: 'Organizations and permissions',
      description:
        'Tenants, invitations, and ownership transfer. Routes declare the permission they need, and startup fails if one names a key outside the catalog.',
    },
    operator: {
      title: 'Operator console',
      description:
        'A separate sign-in for platform staff with an HttpOnly session, CSRF protection, and a second factor. Manage users, read the global audit log, and edit settings.',
    },
    delivery: {
      title: 'Notifications and webhooks',
      description:
        'In-app and email notifications with durable delivery. Outbound webhooks with rotating secrets, signatures, retries, replay, and protection against internal targets.',
    },
    platform: {
      title: 'Assets, settings, and usage',
      description:
        'Private uploads with short-lived grants, typed settings with optimistic concurrency, and idempotent usage events with atomic quota decisions.',
    },
  },
  runtime: {
    eyebrow: 'Runtime',
    title: 'Background work without new infrastructure',
    description:
      'Jobs, schedules, and multi-step workflows run on the PostgreSQL you already have.',
    workflows: {
      title: 'Durable workflows',
      description:
        'Steps survive restarts and retry with fenced leases, so two replicas never run the same step.',
    },
    afterCommit: {
      title: 'Side effects wait for the commit',
      description:
        'Events and jobs raised inside a transaction run only after it commits. A rollback discards them.',
    },
    worker: {
      title: 'One worker process',
      description:
        'A single command runs queues, webhook and notification delivery, and scheduled maintenance.',
    },
    startup: {
      title: 'Startup stops on a bad assembly',
      description:
        'Duplicate routes, unknown middleware, and conflicting error mappings are listed together before the server listens.',
    },
  },
  agents: {
    eyebrow: 'AI-assisted development',
    title: 'Built for coding agents to work in',
    description:
      'The repository tells an agent where to look, what to generate, and which checks prove a change, so it reads less and breaks less.',
    treeLabel: 'What an agent reads first',
    routing: {
      title: 'Task routing',
      description:
        'Each deployable unit has its own rules file and skills, loaded only for the work at hand.',
    },
    generators: {
      title: 'Generators',
      description:
        'One command scaffolds a module or a full feature across API and Web in the house style.',
    },
    context: {
      title: 'Change-scoped context',
      description: 'A command returns the rules, contracts, and tests that apply to the current diff.',
    },
    guards: {
      title: 'Guards',
      description:
        'Import direction, architecture layers, route coverage, and contract drift fail in CI, not in review.',
    },
  },
  cta: {
    title: 'Start with the platform done',
    description:
      'Clone the repository, name your project, and spend the first week on what makes the product yours.',
    githubAction: 'View on GitHub',
  },
} as const;

export default messages;
export type SiteMessages = typeof messages;
