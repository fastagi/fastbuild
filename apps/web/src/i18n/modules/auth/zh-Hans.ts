// Auth translations - Simplified Chinese
import type { LocaleMessageShape } from '../../locale-message-shape';
import type { AuthMessages } from './en-US';

const messages = {
  // Page titles
  welcomeBack: '欢迎回来',
  signInToContinue: '登录以继续访问您的账户',
  createAccount: '创建账户',
  getStarted: '开始使用',
  registrationDisabled: '注册已关闭',
  registrationDisabledMessage: '该平台目前暂不开放注册，请联系管理员获取访问权限。',
  backToSignIn: '返回登录',

  // Form labels
  email: '邮箱',
  password: '密码',
  confirmPassword: '确认密码',
  fullName: '姓名',

  // Form placeholders
  enterEmail: '请输入邮箱地址',
  enterPassword: '请输入密码',
  createPassword: '创建一个强密码',
  confirmYourPassword: '请再次输入密码',
  enterFullName: '请输入您的姓名',

  // Actions
  login: '登录',
  logout: '退出登录',
  register: '注册',
  signIn: '登录',
  signUp: '注册',
  forgotPassword: '忘记密码？',
  demoCredentials: '演示账号',
  demoCredentialsHint: '使用默认账号',

  // Links
  noAccount: '没有账号？',
  hasAccount: '已有账号？',
  rememberMe: '记住我',

  // Terms
  agreeToTerms: '我同意',
  termsOfService: '服务条款',
  and: '和',
  privacyPolicy: '隐私政策',
  legalDocumentsUnpublished: '服务条款和隐私政策尚未发布。',

  // Password requirements
  passwordHint: '请使用 8 到 50 个字符。',
  passwordRequirements: '密码要求',
  passwordReqLength: '至少8个字符',
  passwordReqCase: '包含大小写字母',
  passwordReqNumber: '包含至少一个数字',
  passwordReqSpecial: '包含至少一个特殊字符',

  // Decorative panel
  heroTitle: '构建卓越产品',
  heroSubtitle: '现代化Web脚手架，助力快速可靠的产品交付',
  feature1: 'Next.js 与 Go 起步代码',
  feature2: '登录、会话与受保护路由',
  feature3: 'Web 与 API 可独立部署',
  feature4: '内置英文与中文',

  // Validation messages
  nameRequired: '请输入姓名',
  nameInvalid: '请输入有效的姓名',
  nameMinLength: '姓名至少需要2个字符',
  nameTooLong: '姓名过长',
  emailRequired: '请输入邮箱',
  emailInvalid: '请输入有效的邮箱地址',
  passwordRequired: '请输入密码',
  passwordMinLength: '密码至少需要8个字符',
  passwordTooLong: '密码过长',
  passwordTooShort: '密码过短',
  passwordInvalid: '请输入有效的密码',
  passwordLengthInvalid: '密码长度必须为 8 到 50 个字符',
  confirmPasswordRequired: '请确认密码',
  passwordsDoNotMatch: '两次输入的密码不一致',
  termsRequired: '请同意服务条款和隐私政策后继续',

  // Toast messages
  loginSuccess: '登录成功',
  loginFailed: '登录失败',
  welcomeBackUser: '欢迎回来，{name}',
  logoutSuccess: '退出成功',
  logoutFailed: '退出失败',
  registerSuccess: '注册成功',
  registerFailed: '注册失败',
  accountCreated: '账号创建成功，正在登录...',
  accountDisabled: '该账号已被停用',
  emailAlreadyExists: '该邮箱已注册账号',
  invalidCredentials: '邮箱或密码错误',

  // Social login
  signInWithGoogle: '使用 Google 登录',
  signInWithApple: '使用 Apple 登录',
  signInWithGithub: '使用 GitHub 登录',
  signUpWithGoogle: '使用 Google 注册',
  signUpWithApple: '使用 Apple 注册',
  signUpWithGithub: '使用 GitHub 注册',

  // Passkeys
  signInWithPasskey: '使用通行密钥登录',
  passkeyErrors: {
    alreadyRegistered: '此设备上已有您账号的通行密钥。',
    cancelled: '通行密钥请求已取消或超时，请准备好后重试。',
    expired: '通行密钥请求已过期，请重试。',
    failed: '无法使用该通行密钥，请重试或换用其他方式。',
    limitReached: '通行密钥数量已达上限，请删除不再使用的通行密钥。',
    rateLimited: '尝试次数过多，请稍后再试。',
    rejected: '该通行密钥未被接受，请换用其他方式。',
    unavailable: '通行密钥暂时不可用，请重试。',
    unsupported: '此浏览器或设备不支持通行密钥。',
  },

  // Enterprise SSO & MFA challenge
  orContinueWith: '或使用以下方式登录',
  signInWithProvider: '使用 {provider} 登录',
  ssoStartFailed: '无法完成单点登录，请重试。',
  identityAlreadyLinked: '该第三方账号已关联到另一个账号，请先在那个账号中解除关联。',
  identityProviderConnected: '您的账号已关联此平台的另一个账号，请先解除关联。',
  lastSignInMethod: '这是您唯一的登录方式。请先设置密码或添加其他登录方式。',
  ssoEmailRequired: '对方未提供已验证的邮箱地址。请在对方平台验证主邮箱并允许访问，然后重试。',
  ssoExpired: '此登录请求已过期，或是在其他浏览器中发起的。请重新开始。',
  ssoLinkRequired:
    '无法使用该第三方账号登录。如果您已有账号，请用其他方式登录，然后在“设置 > 安全”中关联。',
  ssoCallback: {
    title: '正在完成登录',
    connectTitle: '正在关联账号',
    pending: '请稍候。',
    failedTitle: '登录未完成',
    connectFailedTitle: '账号未关联',
    cancelled: '您取消了请求或未授予访问权限，未做任何更改。',
    refused: '对方平台未能完成请求。请重试或选择其他方式。',
    signedOut: '您的会话已结束。请登录后重新关联。',
    backToSettings: '返回设置',
    connected: '账号已关联',
  },
  mfaTitle: '双重验证',
  mfaDescription: '请输入身份验证器中的 6 位动态验证码，或输入一次性恢复码。',
  mfaCodeLabel: '验证码或恢复码',
  mfaCodePlaceholder: '000000 或 XXXX-XXXX',
  mfaCodeRequired: '请输入验证码',
  mfaVerifySubmit: '验证并登录',
  mfaInvalidCode: '验证码或恢复码无效。',
  mfaChallengeExpired: '验证会话已过期，请重新登录。',

  // Footer
  copyright: '© {year} FastBuild。保留所有权利。',
} as const satisfies LocaleMessageShape<AuthMessages>;

export default messages;
