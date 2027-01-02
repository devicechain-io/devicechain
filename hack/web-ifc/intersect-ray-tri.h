// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
//
// DeviceChain's replacement for web-ifc 0.79's
// src/cpp/web-ifc/geometry/operations/boolean-utils/intersect-ray-tri.h, written from the
// mathematics. apply.py (hack/web-ifc/ in the DeviceChain repository) puts it there.

#pragma once

#include <glm/glm.hpp>
#include "eps.h"
#include "math.h"

using Vec = glm::dvec3;

namespace fuzzybools
{
	// Whether the ray from origin towards end meets the triangle v0, v1, v2, and where.
	//
	// The plane of the triangle is n . x + offset = 0, with n = (v1 - v0) x (v2 - v0), not made a unit
	// vector, and offset = -n . v0. Putting x = origin + t * (end - origin) into it gives t, in units of
	// the distance from origin to end. A ray whose n . dir is smaller than toleranceParallelTight
	// in size, which includes a triangle without area and a ray without length, meets nothing.
	// The hit may lie a little behind the origin (_TOLERANCE_BACK_DEVIATION_DISTANCE, in units of t)
	// and anywhere beyond end. It is inside when it is on the inner side of all three edges, or
	// outside one by no more than _TOLERANCE_INSIDE_OUTSIDE_PERIMETER, measured on n . (edge x
	// (hit - corner)).
	//
	// What is written: nothing for a parallel ray; t alone for a hit behind the origin; t and
	// d_plane for a miss of the triangle; all three for a hit. d_plane is the signed distance along
	// the unit normal from the origin to the hit. infiniteLength is not used.
	static bool intersect_ray_triangle(const Vec &origin, const Vec &end, const Vec &v0, const Vec &v1, const Vec &v2,
									   Vec &hitPosition, double &t, double &d_plane, bool infiniteLength = false)
	{
		const Vec dir = end - origin;
		const Vec n = glm::cross(v1 - v0, v2 - v0);
		const double facing = glm::dot(n, dir);
		if (std::fabs(facing) < toleranceParallelTight)
		{
			return false;
		}
		const double offset = -glm::dot(n, v0);
		t = -(glm::dot(n, origin) + offset) / facing;
		if (t < -_TOLERANCE_BACK_DEVIATION_DISTANCE)
		{
			return false;
		}
		const Vec hit = origin + t * dir;
		d_plane = glm::dot(glm::normalize(n), t * dir);
		const auto outside = [&](const Vec &from, const Vec &to)
		{
			return glm::dot(n, glm::cross(to - from, hit - from)) < -_TOLERANCE_INSIDE_OUTSIDE_PERIMETER;
		};
		if (outside(v0, v1) || outside(v1, v2) || outside(v2, v0))
		{
			return false;
		}
		hitPosition = hit;
		return true;
	}
}
