package middleware

import "github.com/gin-gonic/gin"

func SkippedPathPrefixes(c *gin.Context, prefixes ...string) bool {
	if len(prefixes) == 0 {
		return false
	}
	path := c.Request.URL.Path
	pathLen := len(path)
	for _, p := range prefixes {
		// "/" 精确匹配根路径，不作为前缀放行所有路径
		if p == "/" {
			if pathLen == 1 {
				return true
			}
			continue
		}
		if pl := len(p); pathLen >= pl && path[:pl] == p {
			return true
		}
	}
	return false
}

// AllowedPathPrefixes 判断路径是否命中任一前缀。
// 空列表 = 不限制（全部命中）。
func AllowedPathPrefixes(c *gin.Context, prefixes ...string) bool {
	if len(prefixes) == 0 {
		return true
	}
	path := c.Request.URL.Path
	pathLen := len(path)
	for _, p := range prefixes {
		if pl := len(p); pathLen >= pl && path[:pl] == p {
			return true
		}
	}
	return false
}

// nonEmptyPrefixes 过滤掉空字符串项。
// 配置里未填的项（如空的 ContextPath）不应被当成「匹配空前缀」而放行一切。
func nonEmptyPrefixes(prefixes []string) []string {
	out := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func Empty() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
	}
}
