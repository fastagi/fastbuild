import type { ReactNode } from 'react';

import { Button } from '@/components/ui/button';
import { SsoProviderIcon } from '@/features/auth/components/sso-provider-icon';
import type { SsoProviderKind } from '@/features/auth/types';

interface SsoProviderButtonProps {
  kind: SsoProviderKind;
  size?: 'default' | 'sm';
  disabled?: boolean;
  loading?: boolean;
  onClick: () => void;
  children: ReactNode;
}

/**
 * One button per provider, all of the same size, because no vendor may be less prominent than
 * another. The colours are the light and dark ones of Google's guidelines, which also satisfy
 * Microsoft and GitHub.
 */
export function SsoProviderButton({ kind, size, children, ...button }: SsoProviderButtonProps) {
  return (
    <Button
      type="button"
      variant="outline"
      size={size}
      className={
        size === 'sm'
          ? undefined
          : 'w-full gap-2.5 border-[#747775] bg-white font-medium text-[#1f1f1f] hover:bg-[#f2f2f2] hover:text-[#1f1f1f] dark:border-[#8e918f] dark:bg-[#131314] dark:text-[#e3e3e3] dark:hover:bg-[#1f1f20] dark:hover:text-[#e3e3e3]'
      }
      {...button}
    >
      <SsoProviderIcon kind={kind} className="size-[18px]" />
      {children}
    </Button>
  );
}
