package io.github.chenfyuan.dbollo.spring.internal;

import org.junit.jupiter.api.Test;

import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;

class PlaceholdersTest {

    @Test
    void extractsKeysDefaultsAndNesting() {
        assertEquals(List.of("a"), ValueRefresher.keysOf("${a}"));
        assertEquals(List.of("a.b"), ValueRefresher.keysOf("${a.b:5s}"));
        assertEquals(List.of("a", "b"), ValueRefresher.keysOf("${a:${b:x}}"));
        assertEquals(List.of("x", "y"), ValueRefresher.keysOf("#{'${x}' + '${y:1}'}"));
        assertEquals(List.of("url"), ValueRefresher.keysOf("${url:http://h:80/p}"));
        assertEquals(List.of(), ValueRefresher.keysOf("literal"));
    }
}
