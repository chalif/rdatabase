# rdatabase Go SDK

```bash
go get github.com/rdatabase/rdatabase/sdk/go
```

```go
package main

import (
    "context"
    "fmt"
    "log"

    rdatabase "github.com/rdatabase/rdatabase/sdk/go"
)

func main() {
    client, err := rdatabase.New(rdatabase.Config{
        BaseURL: "http://localhost:8080",
        APIKey:  "dev-key",
    })
    if err != nil {
        log.Fatal(err)
    }
    ctx := context.Background()

    event, err := client.Capture(ctx, rdatabase.EventInput{
        Type:       "signup",
        UserID:     "u1",
        Properties: map[string]any{"plan": "pro"},
    })
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println(event.ID, event.Version)

    // Optimistic update: 412 if another writer changed the event.
    updated, err := client.Update(ctx, event.ID,
        rdatabase.Patch{Properties: rdatabase.Properties(map[string]any{"plan": "enterprise"})},
        rdatabase.Version(event.Version),
    )
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println(updated.Version)

    page, err := client.List(ctx, rdatabase.ListParams{
        Type:  "signup",
        Limit: 20,
    })
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println(len(page.Events))
}
```

## API

| Метод | Описание |
|---|---|
| `Capture(ctx, EventInput)` | создать событие |
| `CaptureBatch(ctx, []EventInput)` | атомарный батч |
| `Get(ctx, id)` | получить |
| `Update(ctx, id, Patch, *uint64)` | изменить; версия опциональна |
| `Delete(ctx, id, *uint64)` | soft-delete |
| `List(ctx, ListParams)` | список |
| `Count(ctx, CountParams)` | агрегаты |
| `Flush(ctx)` | принудительный сброс |

Хелперы: `Version`, `Time`, `String`, `Properties`.

Ошибки: `*rdatabase.APIError`, проверки `IsNotFound`, `IsConflict`, `IsPrecondition`, `IsAPIError`.

Тесты:

```bash
cd sdk/go && go test ./...
```
