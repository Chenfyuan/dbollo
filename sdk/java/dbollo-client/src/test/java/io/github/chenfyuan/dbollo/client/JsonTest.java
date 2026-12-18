package io.github.chenfyuan.dbollo.client;

import io.github.chenfyuan.dbollo.client.internal.Json;
import org.junit.jupiter.api.Test;

import java.math.BigDecimal;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

class JsonTest {

    @Test
    void parsesServerPayloads() {
        Map<String, Object> m = Json.parseObject("{ \"a\": 1, \"b\": -2.5e1, \"c\": [true, false, null], \"d\": \"x\\u00e9\\t\", \"e\": {} }");
        assertEquals(1L, m.get("a"));
        assertEquals(new BigDecimal("-2.5e1"), m.get("b"));
        assertEquals(java.util.Arrays.asList(true, false, null), m.get("c"));
        assertEquals("xé\t", m.get("d"));
        assertEquals(Map.of(), m.get("e"));
    }

    @Test
    void roundTrips() {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("text", "line1\nline2 \"quoted\" \\ 中文 \u0001");
        m.put("n", 12L);
        m.put("list", List.of("a", 2L));
        m.put("nil", null);
        assertEquals(m, Json.parse(Json.write(m)));
    }

    @Test
    void rejectsGarbage() {
        assertThrows(IllegalArgumentException.class, () -> Json.parse("{\"a\":1"));
        assertThrows(IllegalArgumentException.class, () -> Json.parse("[1,]"));
        assertThrows(IllegalArgumentException.class, () -> Json.parse("{} x"));
        assertThrows(IllegalArgumentException.class, () -> Json.parse("\"\\q\""));
    }
}
