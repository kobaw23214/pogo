package sample.notes;

import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.time.Instant;
import java.util.ArrayList;
import java.util.List;
import java.util.UUID;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Component;

/** Keeps the notes in one JSON file, so data survives a restart and a change of version. */
@Component
public class NoteStore {

    private final Path file;
    private final ObjectMapper json;

    public NoteStore(@Value("${app.data-dir}") String dir, ObjectMapper json) throws IOException {
        this.json = json;
        Path root = Path.of(dir);
        Files.createDirectories(root);
        this.file = root.resolve("notes.json");
    }

    public synchronized List<Note> list() throws IOException {
        if (!Files.exists(file)) {
            return new ArrayList<>();
        }
        return json.readValue(file.toFile(), new TypeReference<List<Note>>() { });
    }

    public synchronized Note add(String text) throws IOException {
        List<Note> notes = list();
        Note note = new Note(UUID.randomUUID().toString(), text, Instant.now());
        notes.add(note);
        Path next = file.resolveSibling("notes.json.next");
        json.writeValue(next.toFile(), notes);
        Files.move(next, file, StandardCopyOption.REPLACE_EXISTING, StandardCopyOption.ATOMIC_MOVE);
        return note;
    }
}
