import { en } from './en.ts';
import { zhHans } from './zh-Hans.ts';

export type MessageKey = keyof typeof en;

export const locale = globalThis.navigator?.language?.startsWith('zh') ? 'zh-Hans' : 'en';
const messages: Record<MessageKey, string> = locale === 'zh-Hans' ? zhHans : en;

export const hasMessage = (key: string): key is MessageKey => key in en;
export const t = (key: MessageKey): string => messages[key];
