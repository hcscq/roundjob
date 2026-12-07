# Test image only. xxl-job-core is fetched at build time and is not copied into the RoundJob module.
FROM maven:3.9.9-eclipse-temurin-17 AS build
WORKDIR /src
COPY pom.xml .
COPY src ./src
RUN mvn -B -DskipTests package

FROM eclipse-temurin:17-jre-jammy
RUN useradd --uid 65532 --create-home --shell /usr/sbin/nologin roundjob
WORKDIR /app
COPY --from=build /src/target/xxl-core-executor.jar /app/xxl-core-executor.jar
USER 65532:65532
EXPOSE 9999
ENTRYPOINT ["java", "-jar", "/app/xxl-core-executor.jar"]
