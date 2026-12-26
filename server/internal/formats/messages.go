package formats

import (
	"encoding/json"
	"fmt"
	"math/big"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// schemaMessage describes a schema violation in Chinese. Kinds that are
// rare in configuration schemas keep the library's English text.
func schemaMessage(k jsonschema.ErrorKind) string {
	switch k := k.(type) {
	case *kind.Type:
		return fmt.Sprintf("类型应为 %s，实际是 %s", typeNames(k.Want), typeName(k.Got))
	case *kind.Enum:
		want := make([]string, len(k.Want))
		for i, v := range k.Want {
			want[i] = show(v)
		}
		if len(want) == 1 {
			return "值必须是 " + want[0]
		}
		return "值必须是其中之一：" + strings.Join(want, "、")
	case *kind.Const:
		return "值必须是 " + show(k.Want)
	case *kind.Required:
		return "缺少必填字段 " + strings.Join(k.Missing, "、")
	case *kind.AdditionalProperties:
		return "不允许的字段 " + strings.Join(k.Properties, "、")
	case *kind.Minimum:
		return fmt.Sprintf("不能小于 %s，实际是 %s", rat(k.Want), rat(k.Got))
	case *kind.Maximum:
		return fmt.Sprintf("不能大于 %s，实际是 %s", rat(k.Want), rat(k.Got))
	case *kind.ExclusiveMinimum:
		return fmt.Sprintf("必须大于 %s，实际是 %s", rat(k.Want), rat(k.Got))
	case *kind.ExclusiveMaximum:
		return fmt.Sprintf("必须小于 %s，实际是 %s", rat(k.Want), rat(k.Got))
	case *kind.MultipleOf:
		return fmt.Sprintf("必须是 %s 的整数倍，实际是 %s", rat(k.Want), rat(k.Got))
	case *kind.MinLength:
		return fmt.Sprintf("长度不能少于 %d 个字符，实际是 %d", k.Want, k.Got)
	case *kind.MaxLength:
		return fmt.Sprintf("长度不能超过 %d 个字符，实际是 %d", k.Want, k.Got)
	case *kind.Pattern:
		return fmt.Sprintf("不符合格式 %s", k.Want)
	case *kind.MinItems:
		return fmt.Sprintf("至少要有 %d 项，实际是 %d 项", k.Want, k.Got)
	case *kind.MaxItems:
		return fmt.Sprintf("最多 %d 项，实际是 %d 项", k.Want, k.Got)
	case *kind.UniqueItems:
		return fmt.Sprintf("第 %d 项和第 %d 项重复", k.Duplicates[0]+1, k.Duplicates[1]+1)
	case *kind.MinProperties:
		return fmt.Sprintf("至少要有 %d 个字段，实际是 %d 个", k.Want, k.Got)
	case *kind.MaxProperties:
		return fmt.Sprintf("最多 %d 个字段，实际是 %d 个", k.Want, k.Got)
	case *kind.Format:
		return fmt.Sprintf("不是合法的 %s 格式", k.Want)
	case *kind.FalseSchema:
		return "这里不允许有值"
	}
	return k.LocalizedString(printer)
}

var typeZh = map[string]string{
	"string": "字符串", "integer": "整数", "number": "数字", "boolean": "布尔值",
	"object": "对象", "array": "数组", "null": "null",
}

func typeName(t string) string {
	if z, ok := typeZh[t]; ok {
		return z
	}
	return t
}

func typeNames(ts []string) string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = typeName(t)
	}
	return strings.Join(out, "或")
}

func rat(r *big.Rat) string {
	if r == nil {
		return "?"
	}
	if r.IsInt() {
		return r.Num().String()
	}
	f, _ := r.Float64()
	return fmt.Sprint(f)
}

func show(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}
