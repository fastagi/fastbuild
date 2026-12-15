import { Alert, AlertDescription } from '@fastbuild/ui';
import type { ReactNode } from 'react';
import { errorMessage } from '@/lib/error.ts';

interface RowProps {
  readonly label: ReactNode;
  readonly hint?: ReactNode;
  readonly children?: ReactNode;
}

/** One labelled line inside a Card. */
export function Row({ label, hint, children }: RowProps) {
  return (
    <div className="flex min-h-14 items-center justify-between gap-6 border-b px-4 py-3 text-sm last:border-b-0">
      <div className="min-w-0">
        <div className="truncate">{label}</div>
        {hint ? <div className="mt-0.5 text-xs text-muted-foreground">{hint}</div> : null}
      </div>
      <div className="min-w-0 text-right">{children}</div>
    </div>
  );
}

export function Failure({ error }: { readonly error: unknown }) {
  return error ? (
    <Alert variant="destructive">
      <AlertDescription>{errorMessage(error)}</AlertDescription>
    </Alert>
  ) : null;
}
