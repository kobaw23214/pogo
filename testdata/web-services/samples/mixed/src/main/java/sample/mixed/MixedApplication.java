package sample.mixed;

import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;

@SpringBootApplication
public class MixedApplication {

    /** What /api/info reports. The acceptance scripts change this line to make a second version. */
    public static final String VERSION = "1";

    public static void main(String[] args) {
        SpringApplication.run(MixedApplication.class, args);
    }
}
