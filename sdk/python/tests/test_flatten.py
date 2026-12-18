import pytest

from dbollo import ConfigSnapshot, DbolloError, flatten, parse_document


def snap(fmt: str, body: str) -> ConfigSnapshot:
    return ConfigSnapshot("ns", fmt, 1, 1, False, {"content": body})


def test_json_is_flattened_like_spring():
    s = snap("json", '{"a":{"b":1,"c":[true,null,{"d":"x"}],"e":{},"f":[]},"g":1.5}')
    assert flatten(s) == {
        "a.b": "1", "a.c[0]": "true", "a.c[1]": "", "a.c[2].d": "x", "a.e": "", "a.f": "", "g": "1.5",
    }
    assert parse_document(s)["a"]["b"] == 1


def test_json_must_be_an_object():
    with pytest.raises(DbolloError):
        flatten(snap("json", "[1,2]"))


def test_yaml_is_flattened_and_later_documents_win():
    pytest.importorskip("yaml")
    s = snap("yaml", "limits:\n  qps: 100\n  enabled: true\nhosts: [a, b]\n---\nlimits:\n  qps: 300\n")
    assert flatten(s) == {"limits.qps": "300", "limits.enabled": "true", "hosts[0]": "a", "hosts[1]": "b"}
    assert parse_document(s) == [{"limits": {"qps": 100, "enabled": True}, "hosts": ["a", "b"]}, {"limits": {"qps": 300}}]


def test_properties_and_text():
    assert flatten(ConfigSnapshot("ns", "properties", 1, 1, False, {"a": "1"})) == {"a": "1"}
    assert flatten(snap("text", "hello")) == {}
    assert flatten(snap("json", "  ")) == {}
    with pytest.raises(DbolloError):
        parse_document(snap("text", "hello"))
