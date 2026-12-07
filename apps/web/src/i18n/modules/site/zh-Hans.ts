import type { LocaleMessageShape } from '../../locale-message-shape';
import type { SiteMessages } from './en-US';

const messages = {
  nav: {
    home: '首页',
    console: '控制台',
  },
  footer: {
    tagline: 'AI 时代全栈脚手架',
    copyright: '© {year} FastBuild。保留所有权利。',
  },
  hero: {
    eyebrow: '开源全栈脚手架',
    titlePrefix: '只写业务。',
    titleAccent: '平台已经就绪。',
    description:
      'FastBuild 包含 Go API、Next.js 应用、管理控制台，以及桌面端和移动端，它们共用一份 HTTP 契约。账号、租户、权限、审计、后台任务和 CI 第一天就能用。',
    primaryAction: '开始使用',
    secondaryAction: '查看控制台',
    facts: {
      surfaces: '个可独立部署的应用，一份契约',
      starters: '个业务模块，其中八个按需启用',
      database: '个 PostgreSQL 版本在 CI 中验证',
    },
  },
  terminal: {
    label: '从空目录到运行中的整套服务',
    init: '给项目命名，只需一次',
    module: '生成一个租户隔离的模块',
    sync: '重新生成依赖注入图和契约类型',
    verify: '只运行本次改动需要的检查',
    dev: 'PostgreSQL、API、Web、Admin 全部启动',
  },
  surfaces: {
    eyebrow: '架构',
    title: '五个应用，一份契约',
    description:
      '每个应用独立部署，互不引用源码。它们通过一份 OpenAPI 3.1 契约协作：由它生成 TypeScript 类型、校验 Go 路由，并在 CI 中拦截破坏性变更。',
    contract: '所有应用都以这份契约为准',
    api: {
      name: 'API',
      role: '模块化单体，业务模块按需开启，自带迁移和后台进程。',
    },
    web: {
      name: 'Web',
      role: '面向客户的应用，支持服务端渲染，会话由服务端管理。',
    },
    admin: {
      name: '管理控制台',
      role: '运营人员使用的控制台，以静态文件部署到任意 CDN。',
    },
    desktop: {
      name: '桌面端',
      role: '原生客户端，令牌保存在系统钥匙串中。',
    },
    mobile: {
      name: '移动端',
      role: 'iOS 与 Android 客户端，令牌保存在安全存储中。',
    },
  },
  features: {
    eyebrow: '业务模块',
    title: '每个产品都要重做一遍的部分',
    description:
      '默认启用三个模块，其余在产品需要时再打开。小应用不会背上用不到的多租户和集成代码。',
    defaultTag: '默认',
    optionalTag: '可选',
    accounts: {
      title: '账号与登录',
      description:
        '注册、密码重置、可吊销的会话（含空闲与绝对过期）、TOTP 两步验证与恢复码、OIDC 单点登录，以及原生客户端使用的轮换令牌。',
    },
    access: {
      title: 'API 密钥与审计',
      description:
        '用户自有的密钥只保存哈希并精确限定权限范围；每次写操作都有审计记录，带结构化的变更详情和保留期限。',
    },
    tenancy: {
      title: '组织与权限',
      description:
        '租户、邀请与所有权转移。路由直接声明所需权限，声明了目录之外的权限时服务拒绝启动。',
    },
    operator: {
      title: '运营控制台',
      description:
        '平台人员使用独立的登录入口，带 HttpOnly 会话、CSRF 防护和两步验证，可管理用户、查看全局审计日志、修改设置。',
    },
    delivery: {
      title: '通知与 Webhook',
      description:
        '站内与邮件通知，投递可靠不丢失。出站 Webhook 支持密钥轮换、签名、重试与重放，并阻止指向内网的目标地址。',
    },
    platform: {
      title: '文件、设置与用量',
      description:
        '私有上传配合短时授权，类型化设置带乐观并发控制，用量事件幂等写入并原子地判定配额。',
    },
  },
  runtime: {
    eyebrow: '运行时',
    title: '后台任务不需要新的基础设施',
    description: '任务、定时调度和多步骤工作流都运行在你已有的 PostgreSQL 上。',
    workflows: {
      title: '持久化工作流',
      description: '步骤在重启后继续执行，重试时带租约保护，两个副本不会同时执行同一步。',
    },
    afterCommit: {
      title: '副作用等事务提交后再执行',
      description: '事务中触发的事件和任务，只在提交之后运行；回滚则直接丢弃。',
    },
    worker: {
      title: '一个后台进程',
      description: '一条命令同时运行队列、Webhook 与通知投递，以及定时清理任务。',
    },
    startup: {
      title: '装配有误时拒绝启动',
      description: '重复的路由、未知的中间件、冲突的错误映射，会在服务监听之前一次性列出。',
    },
  },
  agents: {
    eyebrow: 'AI 辅助开发',
    title: '为编码智能体而设计的仓库',
    description:
      '仓库会告诉智能体该看哪里、该生成什么、哪些检查能证明改动正确，让它读得更少、改坏得更少。',
    treeLabel: '智能体最先读取的内容',
    routing: {
      title: '任务路由',
      description: '每个可部署单元都有自己的规则文件和技能，只在处理相关任务时加载。',
    },
    generators: {
      title: '代码生成器',
      description: '一条命令按项目约定生成一个模块，或一个贯穿 API 与 Web 的完整功能。',
    },
    context: {
      title: '按改动提供上下文',
      description: '一条命令返回当前改动涉及的规则、契约和测试。',
    },
    guards: {
      title: '自动守卫',
      description: '依赖方向、架构分层、路由覆盖和契约漂移在 CI 中就会失败，不必等到评审。',
    },
  },
  cta: {
    title: '从平台已完成的地方开始',
    description: '克隆仓库，给项目起个名字，把第一周用在真正属于你产品的部分上。',
    githubAction: '在 GitHub 查看',
  },
} as const satisfies LocaleMessageShape<SiteMessages>;

export default messages;
