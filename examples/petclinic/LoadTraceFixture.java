package org.springframework.samples.petclinic;

import java.io.IOException;

import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;

import org.springframework.beans.factory.annotation.Value;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Component;
import org.springframework.web.filter.OncePerRequestFilter;

/** Test-only modification to the pinned upstream application. */
@Component
final class LoadTraceFixture extends OncePerRequestFilter {
    private final JdbcTemplate database;
    private final int extraQueries;

    LoadTraceFixture(JdbcTemplate database, @Value("${loadtrace.extra-queries:0}") int extraQueries) {
        this.database = database;
        if (extraQueries < 0 || extraQueries > 32) {
            throw new IllegalArgumentException("Invalid fixture query count");
        }
        this.extraQueries = extraQueries;
    }

    @Override
    protected void doFilterInternal(
            HttpServletRequest request, HttpServletResponse response, FilterChain chain)
            throws ServletException, IOException {
        if ("GET".equals(request.getMethod())
                && (request.getContextPath() + "/api/owners/1").equals(request.getRequestURI())) {
            for (int i = 0; i < extraQueries; i++) {
                database.queryForObject(
                        "select sum(amount) from loadtrace_fixture where category = ?", Long.class, i);
            }
        }
        chain.doFilter(request, response);
    }
}
