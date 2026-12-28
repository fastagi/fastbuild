# Capabilities

> **Technical capability layer**

`capabilities` provides reusable technical processing that is independent of business workflows.
Modules, infrastructure, and assembly code may call these capabilities, but a capability does not
own HTTP routes, product flows, or persistent workflows.

## Architecture Position

```text
internal/modules -------+
                        v
internal/infra --> internal/capabilities --> pkg
```

Import direction follows [`../../docs/PACKAGE_BOUNDARIES.md`](../../docs/PACKAGE_BOUNDARIES.md):
capabilities may depend on `pkg/` and the standard library, but must not depend on
`internal/infra/` or `internal/modules/`.

## Available Capabilities

| Capability | Package | Description |
| --- | --- | --- |
| **idgen** | `capabilities/idgen` | UUID, Snowflake, and NanoID generation |
| **crypto** | `capabilities/crypto` | Encryption with rotating key rings, hashing, and password utilities |
| **ai** | `capabilities/ai` | Provider-neutral, bounded AI execution with OpenAI and Anthropic adapters, structured output, and a tool loop |
| **lock** | `capabilities/lock` | Named lease locks across replicas with owner tokens, renewal, and fencing tokens |
| **realtime** | `capabilities/realtime` | Publish/subscribe hints for event streams, with bounded subscribers and connection limits; `infra/realtime` carries them across replicas |
| **storage** | `capabilities/storage` | Provider-neutral object storage seam with rooted local and R2 adapters |
| **workflow** | `capabilities/workflow` | Queue, retry, and scheduler primitives with memory and PostgreSQL durable-task drivers |
| **workflow/durable** | `capabilities/workflow/durable` | Durable multi-step workflow engine on the PostgreSQL queue: checkpointed steps, sleep, typed tokens, leases |

Capabilities that reach outside the process ship a test fake in a `<capability>test` package
beside them (`workflow/workflowtest`, `ai/aitest`, `storage/storagetest`), named after
`net/http/httptest`. Only test code may import them. See
[`../../docs/TESTING_FAKES.md`](../../docs/TESTING_FAKES.md).

## Example

```go
import (
    "github.com/fastagi/fastbuild/api/internal/capabilities/crypto"
    "github.com/fastagi/fastbuild/api/internal/capabilities/idgen"
)

// ID generation
uuid := idgen.UUID()             // UUID v4
snowflake := idgen.Snowflake()   // Snowflake ID
nanoID := idgen.NanoID()         // NanoID
shortID := idgen.ShortID()       // Short ID

// Encryption at rest with a key that can be rotated: encrypts with the current key,
// decrypts with the current or any previous key. See docs/KEY_ROTATION.md.
keys, _ := crypto.NewKeyRing(currentKey, previousKeys...)
ciphertext, _ := keys.EncryptString("sensitive data")
plaintext, _ := keys.DecryptString(ciphertext)

// Password hashing
hash, _ := crypto.HashPassword("password")
ok := crypto.VerifyPassword("password", hash)

// HMAC signing
signature := crypto.HMACSHA256Hex("data", "key")
```

## Design Rules

### Do

- Provide one explicit technical capability.
- Name interfaces with a verb and object, such as `Encrypt()` or `Generate()`.
- Hide implementation details from callers.
- Depend only on the standard library, `pkg/`, or subpackages of the same capability.

### Do Not

- Add business decisions or workflow rules.
- Own HTTP routes, product flows, or starter registration.
- Depend on `internal/infra/` or `internal/modules/`.
- Become an undifferentiated `utils`, `helpers`, or `common` package.

## Adding A Capability

1. Create a focused directory under `capabilities/`.
2. Define the interface and implementation.
3. Add focused tests.
4. If the capability reaches outside the process, add a fake in a `<capability>test` package and
   document it in `docs/TESTING_FAKES.md`.
5. Update this README.
