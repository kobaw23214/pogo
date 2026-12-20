package sample.mixed;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.web.client.TestRestTemplate;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.test.context.DynamicPropertyRegistry;
import org.springframework.test.context.DynamicPropertySource;

@SpringBootTest(webEnvironment = SpringBootTest.WebEnvironment.RANDOM_PORT)
class MixedApplicationTest {

    @Autowired
    TestRestTemplate http;

    @DynamicPropertySource
    static void properties(DynamicPropertyRegistry registry) throws IOException {
        Path dir = Files.createTempDirectory("notes");
        registry.add("app.data-dir", dir::toString);
        registry.add("server.address", () -> "127.0.0.1");
    }

    @Test
    void health() {
        assertThat(http.getForEntity("/health", Map.class).getStatusCode()).isEqualTo(HttpStatus.OK);
    }

    @Test
    void aNoteIsKept() {
        ResponseEntity<Map> created = http.postForEntity("/api/notes", Map.of("text", " 买牛奶 "), Map.class);
        assertThat(created.getStatusCode()).isEqualTo(HttpStatus.CREATED);
        assertThat(http.getForObject("/api/notes", String.class)).contains("\"text\":\"买牛奶\"");
    }
}
