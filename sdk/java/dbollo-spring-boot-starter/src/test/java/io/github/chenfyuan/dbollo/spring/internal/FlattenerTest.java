package io.github.chenfyuan.dbollo.spring.internal;

import org.junit.jupiter.api.Test;

import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;

class FlattenerTest {

    @Test
    void yamlIsFlattenedLikeApplicationYml() {
        Map<String, String> m = Flattener.yaml("rules", "limits:\n  qps: 100\n  regions: [sg, hk]\nname: x\n");
        assertEquals(Map.of("limits.qps", "100", "limits.regions[0]", "sg", "limits.regions[1]", "hk", "name", "x"), m);
    }

    @Test
    void jsonIsFlattened() {
        Map<String, String> m = Flattener.json("{\"a\":{\"b\":true,\"c\":[1,{\"d\":null}]},\"e\":\"x\",\"f\":[]}");
        assertEquals(Map.of("a.b", "true", "a.c[0]", "1", "a.c[1].d", "", "e", "x", "f", ""), m);
    }
}
