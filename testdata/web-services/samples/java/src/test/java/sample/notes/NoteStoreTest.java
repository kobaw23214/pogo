package sample.notes;

import static org.assertj.core.api.Assertions.assertThat;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.datatype.jsr310.JavaTimeModule;
import java.io.IOException;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class NoteStoreTest {

    @TempDir
    Path dir;

    private NoteStore open() throws IOException {
        return new NoteStore(dir.toString(), new ObjectMapper().registerModule(new JavaTimeModule()));
    }

    @Test
    void notesSurviveAReopen() throws IOException {
        open().add("买牛奶");
        assertThat(open().list()).extracting(Note::text).containsExactly("买牛奶");
    }

    @Test
    void anEmptyStoreHasNoNotes() throws IOException {
        assertThat(open().list()).isEmpty();
    }
}
