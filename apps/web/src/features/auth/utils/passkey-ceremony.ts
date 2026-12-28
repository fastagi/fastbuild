import type {
  PasskeyAssertion,
  PasskeyAssertionOptions,
  PasskeyCredentialJson,
} from '@/features/auth/types';

export type PasskeyCeremonyFailure = 'alreadyRegistered' | 'cancelled' | 'failed' | 'unsupported';

/** A ceremony that ended in the browser, before the server saw an answer. */
export class PasskeyCeremonyError extends Error {
  constructor(
    readonly reason: PasskeyCeremonyFailure,
    options?: ErrorOptions
  ) {
    super(`Passkey ceremony ended: ${reason}`, options);
    this.name = 'PasskeyCeremonyError';
  }
}

export function isPasskeySupported(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.PublicKeyCredential === 'function' &&
    typeof navigator.credentials?.get === 'function'
  );
}

/** Whether the browser can offer passkeys inside the autofill list of an input. */
export async function isPasskeyAutofillSupported(): Promise<boolean> {
  if (!isPasskeySupported()) return false;
  try {
    return (await PublicKeyCredential.isConditionalMediationAvailable?.()) === true;
  } catch {
    return false;
  }
}

/** Browsers allow one ceremony at a time, so starting one ends the autofill request before it. */
let activeCeremony: AbortController | null = null;

async function runCeremony(
  start: (signal: AbortSignal) => Promise<Credential | null>,
  signal?: AbortSignal
): Promise<PasskeyCredentialJson> {
  if (!isPasskeySupported()) throw new PasskeyCeremonyError('unsupported');
  activeCeremony?.abort();
  const ceremony = new AbortController();
  activeCeremony = ceremony;
  const abort = () => ceremony.abort();
  signal?.addEventListener('abort', abort, { once: true });
  if (signal?.aborted) abort();

  try {
    const credential = await start(ceremony.signal);
    if (!credential) throw new PasskeyCeremonyError('cancelled');
    return serializeCredential(credential as PublicKeyCredential);
  } catch (error) {
    throw error instanceof PasskeyCeremonyError
      ? error
      : new PasskeyCeremonyError(failureReason(error), { cause: error });
  } finally {
    signal?.removeEventListener('abort', abort);
    if (activeCeremony === ceremony) activeCeremony = null;
  }
}

/** Browsers report a dismissed prompt, a timeout, and no matching passkey all as NotAllowedError. */
function failureReason(error: unknown): PasskeyCeremonyFailure {
  const name = error instanceof Error || error instanceof DOMException ? error.name : '';
  if (name === 'NotAllowedError' || name === 'AbortError') return 'cancelled';
  if (name === 'InvalidStateError') return 'alreadyRegistered';
  if (name === 'NotSupportedError' || name === 'ConstraintError') return 'unsupported';
  return 'failed';
}

export function createPasskey(
  options: PublicKeyCredentialCreationOptionsJSON
): Promise<PasskeyCredentialJson> {
  return runCeremony(signal =>
    navigator.credentials.create({ publicKey: parseCreationOptions(options), signal })
  );
}

/** Asks for a passkey with the browser's own prompt. */
export async function promptForPasskey(
  begin: () => Promise<PasskeyAssertionOptions>
): Promise<PasskeyAssertion> {
  if (!isPasskeySupported()) throw new PasskeyCeremonyError('unsupported');
  const options = await begin();
  const credential = await runCeremony(signal =>
    navigator.credentials.get({ publicKey: parseRequestOptions(options.public_key), signal })
  );
  return { challenge_token: options.challenge_token, credential };
}

/** Waits, without any prompt, until the user picks a passkey from an input's autofill list. */
export async function waitForAutofilledPasskey(
  options: PasskeyAssertionOptions,
  signal: AbortSignal
): Promise<PasskeyAssertion> {
  const credential = await runCeremony(
    ceremonySignal =>
      navigator.credentials.get({
        publicKey: parseRequestOptions(options.public_key),
        mediation: 'conditional',
        signal: ceremonySignal,
      }),
    signal
  );
  return { challenge_token: options.challenge_token, credential };
}

// The native JSON helpers are missing before Chrome 129 and Safari 18.4, and some password
// managers return a credential without toJSON. Only the fields the API sends or reads are covered.

function parseCreationOptions(
  options: PublicKeyCredentialCreationOptionsJSON
): PublicKeyCredentialCreationOptions {
  if (typeof PublicKeyCredential.parseCreationOptionsFromJSON === 'function') {
    return PublicKeyCredential.parseCreationOptionsFromJSON(options);
  }
  return {
    ...options,
    challenge: decodeBase64Url(options.challenge),
    user: { ...options.user, id: decodeBase64Url(options.user.id) },
    excludeCredentials: options.excludeCredentials?.map(decodeDescriptor),
  } as PublicKeyCredentialCreationOptions;
}

function parseRequestOptions(
  options: PublicKeyCredentialRequestOptionsJSON
): PublicKeyCredentialRequestOptions {
  if (typeof PublicKeyCredential.parseRequestOptionsFromJSON === 'function') {
    return PublicKeyCredential.parseRequestOptionsFromJSON(options);
  }
  return {
    ...options,
    challenge: decodeBase64Url(options.challenge),
    allowCredentials: options.allowCredentials?.map(decodeDescriptor),
  } as PublicKeyCredentialRequestOptions;
}

function decodeDescriptor(descriptor: PublicKeyCredentialDescriptorJSON) {
  return { ...descriptor, id: decodeBase64Url(descriptor.id) };
}

function serializeCredential(credential: PublicKeyCredential): PasskeyCredentialJson {
  if (typeof credential.toJSON === 'function') {
    return credential.toJSON() as unknown as PasskeyCredentialJson;
  }
  const response: Record<string, unknown> = {
    clientDataJSON: encodeBase64Url(credential.response.clientDataJSON),
  };
  if ('attestationObject' in credential.response) {
    const attestation = credential.response as AuthenticatorAttestationResponse;
    response.attestationObject = encodeBase64Url(attestation.attestationObject);
    response.transports = attestation.getTransports?.() ?? [];
  } else {
    const assertion = credential.response as AuthenticatorAssertionResponse;
    response.authenticatorData = encodeBase64Url(assertion.authenticatorData);
    response.signature = encodeBase64Url(assertion.signature);
    if (assertion.userHandle) response.userHandle = encodeBase64Url(assertion.userHandle);
  }
  return {
    id: credential.id,
    rawId: encodeBase64Url(credential.rawId),
    type: 'public-key',
    ...(credential.authenticatorAttachment
      ? { authenticatorAttachment: credential.authenticatorAttachment }
      : {}),
    clientExtensionResults: {},
    response,
  };
}

function decodeBase64Url(value: string): ArrayBuffer {
  const binary = atob(value.replace(/-/g, '+').replace(/_/g, '/'));
  return Uint8Array.from(binary, character => character.charCodeAt(0)).buffer;
}

function encodeBase64Url(value: ArrayBuffer): string {
  const binary = Array.from(new Uint8Array(value), byte => String.fromCharCode(byte)).join('');
  return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}
