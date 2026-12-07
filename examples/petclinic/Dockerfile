FROM maven:3.9.11-eclipse-temurin-21 AS build
ARG PETCLINIC_REVISION=d8026bb5bcc58145b95a66a7f8e7694f0fae142f
WORKDIR /src
RUN curl --fail --silent --show-error --location --retry 2 \
    "https://api.github.com/repos/spring-petclinic/spring-petclinic-rest/tarball/${PETCLINIC_REVISION}" \
    -o /tmp/source.tgz && tar -xzf /tmp/source.tgz --strip-components=1 && rm /tmp/source.tgz
COPY LoadTraceFixture.java src/main/java/org/springframework/samples/petclinic/
RUN mvn -B -ntp compile jar:jar spring-boot:repackage && cp target/spring-petclinic-rest-*.jar /tmp/petclinic.jar

FROM eclipse-temurin:21-jre
RUN useradd --system --uid 10001 petclinic
USER 10001
COPY --from=build /tmp/petclinic.jar /app/petclinic.jar
ENTRYPOINT ["java", "-Xmx384m", "-jar", "/app/petclinic.jar"]
