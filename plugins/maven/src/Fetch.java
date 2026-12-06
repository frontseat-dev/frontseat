import java.nio.file.Files;
import java.nio.file.Path;
import java.security.KeyStore;
import java.security.cert.CertificateFactory;
import java.util.ArrayList;
import java.util.Arrays;

/** Runs the pinned Maven with the worker's TLS authorities in the JDK's native format. */
class Fetch {
    public static void main(String[] args) throws Exception {
        var command = new ArrayList<>(Arrays.asList(args).subList(1, args.length));
        String bundle = System.getenv("SSL_CERT_FILE");
        Path store = null;
        int status;
        try {
            if (bundle != null && !bundle.isEmpty()) {
                var keys = KeyStore.getInstance("PKCS12");
                keys.load(null, null);
                try (var input = Files.newInputStream(Path.of(bundle))) {
                    var certificates = CertificateFactory.getInstance("X.509").generateCertificates(input);
                    if (certificates.isEmpty()) {
                        throw new IllegalArgumentException("SSL_CERT_FILE contains no trusted certificates");
                    }
                    int index = 0;
                    for (var certificate : certificates) {
                        keys.setCertificateEntry("authority-" + ++index, certificate);
                    }
                }
                store = Files.createTempFile(Path.of(args[0]).toAbsolutePath(), "maven-ca-", ".p12");
                try (var output = Files.newOutputStream(store)) {
                    keys.store(output, "changeit".toCharArray());
                }
                command.add(1, "-Djavax.net.ssl.trustStore=" + store);
                command.add(2, "-Djavax.net.ssl.trustStoreType=PKCS12");
                command.add(3, "-Djavax.net.ssl.trustStorePassword=changeit");
            }
            var maven = new ProcessBuilder(command).inheritIO();
            // The JVM caches its temporary directory before Maven reads CLI properties.
            var home = Path.of(args[0]).toRealPath();
            maven.environment().put("JAVA_TOOL_OPTIONS", "-Djava.io.tmpdir=\"" + home + "\"");
            status = maven.start().waitFor();
        } finally {
            if (store != null) {
                Files.deleteIfExists(store);
            }
        }
        System.exit(status);
    }
}
