# rdatabase Kotlin / Android SDK

Kotlin JVM-библиотека, совместимая с Android (Java 11 bytecode, OkHttp). Для сборки нужен JDK 17+.

## Подключение

В `settings.gradle.kts`:

```kotlin
include(":rdatabase-sdk")
project(":rdatabase-sdk").projectDir = file("path/to/sdk/kotlin")
```

В `build.gradle.kts` приложения:

```kotlin
implementation(project(":rdatabase-sdk"))
```

Или соберите JAR: `gradle jar` → `build/libs/rdatabase-sdk-0.1.0.jar`.

## Использование

```kotlin
val client = RDatabaseClient(
    RDatabaseConfig(
        baseUrl = "http://10.0.2.2:8080", // Android emulator -> host
        apiKey = "dev-key",
        namespace = "default",
    )
)

// Не блокируйте main thread.
lifecycleScope.launch(Dispatchers.IO) {
    val event = client.capture(
        EventInput(type = "signup", userId = "u1", properties = mapOf("plan" to "pro"))
    )
    val updated = client.update(event.id, Patch(properties = mapOf("plan" to "enterprise")), version = event.version)
    val page = client.list(ListParams(type = "signup", limit = 20))
    val stats = client.count(CountParams(groupBy = "type"))
    client.delete(event.id, version = updated.version)
    client.flush()
}
```

`RDatabaseException` содержит `status`, `code`, `field`, `requestId`.

- Версия — `Long`; timestamp — строка RFC3339.
- Android: cleartext HTTP по умолчанию запрещён; для локальной разработки используйте `usesCleartextTraffic` или HTTPS.
- `close()` освобождает пул соединений, если клиент создал OkHttp сам.

Тесты: `./gradlew test` (MockWebServer).
